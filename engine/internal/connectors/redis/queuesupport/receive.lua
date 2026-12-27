-- Hands out messages that are due, and hides them for a while.
-- KEYS: exists, due, body, tries, wake
-- ARGV: how many at most, for how many microseconds to hide them, how many tries a message has
-- (0 for any number)
-- Returns nothing if the queue is gone. Otherwise: in how many microseconds the next
-- message is due (-1 if there is none), how many were given up on, and then the ID, the text
-- and the number of tries of each message.
if redis.call('EXISTS', KEYS[1]) == 0 then
  return {}
end
local time = redis.call('TIME')
local now = time[1] * 1000000 + time[2]
local limit, hide, max = tonumber(ARGV[1]), tonumber(ARGV[2]), tonumber(ARGV[3])
local out, found, dropped = {-1, 0}, 0, 0

while found < limit do
  local ids = redis.call('ZRANGEBYSCORE', KEYS[2], '-inf', string.format('%.0f', now), 'LIMIT', 0, math.min(limit - found, 100))
  if #ids == 0 then
    break
  end
  for _, id in ipairs(ids) do
    local text = redis.call('HGET', KEYS[3], id)
    local tries = redis.call('HINCRBY', KEYS[4], id, 1)
    if not text or max > 0 and tries > max then
      redis.call('ZREM', KEYS[2], id)
      redis.call('HDEL', KEYS[3], id)
      redis.call('HDEL', KEYS[4], id)
      dropped = dropped + 1
    else
      redis.call('ZADD', KEYS[2], string.format('%.0f', now + hide), id)
      out[#out + 1] = id
      out[#out + 1] = text
      out[#out + 1] = tries
      found = found + 1
    end
  end
end

local first = redis.call('ZRANGE', KEYS[2], 0, 0, 'WITHSCORES')
if #first > 0 then
  out[1] = math.max(first[2] - now, 0)
end
out[2] = dropped
return out
