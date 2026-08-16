-- Atomic token-bucket check-and-consume. Runs as a single Lua script so the
-- read-modify-write cycle can't race under concurrent requests to the same
-- key — a get-then-set from application code would let two concurrent
-- requests both read "1 token left" and both consume it.
--
-- KEYS[1] = bucket key
-- ARGV[1] = capacity (max tokens, i.e. max burst)
-- ARGV[2] = refill_rate (tokens added per second)
-- ARGV[3] = now (unix seconds, float)
-- ARGV[4] = requested tokens (normally 1)
--
-- Returns {allowed (0 or 1), tokens_remaining}

local key = KEYS[1]
local capacity = tonumber(ARGV[1])
local refill_rate = tonumber(ARGV[2])
local now = tonumber(ARGV[3])
local requested = tonumber(ARGV[4])

local bucket = redis.call("HMGET", key, "tokens", "timestamp")
local tokens = tonumber(bucket[1])
local timestamp = tonumber(bucket[2])

if tokens == nil then
    tokens = capacity
    timestamp = now
end

local elapsed = math.max(0, now - timestamp)
tokens = math.min(capacity, tokens + elapsed * refill_rate)

local allowed = 0
if tokens >= requested then
    tokens = tokens - requested
    allowed = 1
end

redis.call("HMSET", key, "tokens", tokens, "timestamp", now)
-- Expire idle buckets instead of keeping them forever: enough time for a
-- fully-drained bucket to refill, plus slack.
local ttl = math.ceil(capacity / refill_rate) + 60
redis.call("EXPIRE", key, ttl)

return {allowed, tokens}
