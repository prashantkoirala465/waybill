-- Atomic circuit-breaker admission check for one endpoint. Runs as a single
-- Lua script so the open -> half_open transition (which must let through
-- exactly one probe, not one per concurrent worker) can't race — two workers
-- checking concurrently after cooldown must never both see "allowed" as the
-- probe.
--
-- KEYS[1] = circuit key
-- ARGV[1] = now (unix seconds)
-- ARGV[2] = open_cooldown_seconds
-- ARGV[3] = half_open_probe_timeout_seconds
--
-- Returns 1 (allowed to dispatch) or 0 (skip — circuit is open).

local key = KEYS[1]
local now = tonumber(ARGV[1])
local cooldown = tonumber(ARGV[2])
local half_open_timeout = tonumber(ARGV[3])

local data = redis.call("HMGET", key, "state", "opened_at", "half_open_at")
local state = data[1] or "closed"
local opened_at = tonumber(data[2]) or 0
local half_open_at = tonumber(data[3]) or 0

if state == "closed" then
    return 1
end

if state == "open" then
    if now - opened_at >= cooldown then
        redis.call("HSET", key, "state", "half_open", "half_open_at", now)
        return 1
    end
    return 0
end

if state == "half_open" then
    -- A probe should already be in flight. If it's been open this long
    -- without a Report() call resolving it, the worker that took it almost
    -- certainly crashed or was killed mid-dispatch — don't let one lost
    -- probe wedge the circuit open forever. Allow a fresh one.
    if now - half_open_at >= half_open_timeout then
        redis.call("HSET", key, "half_open_at", now)
        return 1
    end
    return 0
end

return 1
