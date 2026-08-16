-- Records one real dispatch outcome (never called for a request the
-- circuit breaker itself skipped — see CircuitBreaker.Report's doc for why
-- that distinction matters).
--
-- KEYS[1] = circuit key
-- ARGV[1] = success (1 or 0)
-- ARGV[2] = now (unix seconds)
-- ARGV[3] = failure_threshold
-- ARGV[4] = key_ttl_seconds
--
-- Returns the resulting state as a string.

local key = KEYS[1]
local success = tonumber(ARGV[1])
local now = tonumber(ARGV[2])
local threshold = tonumber(ARGV[3])
local ttl = tonumber(ARGV[4])

-- HGET on a field that's never been set returns Lua nil/false, not the
-- string "closed" — every read of "state" below must account for that, and
-- this call guarantees the field exists at all so the final HGET can never
-- return nil (which go-redis's client would otherwise surface as a spurious
-- redis.Nil error, even though nothing actually went wrong).
redis.call("HSETNX", key, "state", "closed")

if success == 1 then
    redis.call("HSET", key, "state", "closed", "consecutive_failures", 0)
else
    local failures = redis.call("HINCRBY", key, "consecutive_failures", 1)
    local state = redis.call("HGET", key, "state") or "closed"
    if state == "half_open" or failures >= threshold then
        redis.call("HSET", key, "state", "open", "opened_at", now)
    end
end

redis.call("EXPIRE", key, ttl)
return redis.call("HGET", key, "state")
