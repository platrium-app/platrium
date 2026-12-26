-- Changes for how long messages stay hidden, counted from now. One that somebody else
-- received meanwhile is left alone.
-- KEYS: exists, due, body, tries, wake
-- ARGV: for how many microseconds, and then the ID and the number of tries of each message
local time = redis.call('TIME')
local due = time[1] * 1000000 + time[2] + ARGV[1]
local sooner = false
for i = 2, #ARGV, 2 do
  if redis.call('HGET', KEYS[4], ARGV[i]) == ARGV[i + 1] then
    local before = redis.call('ZSCORE', KEYS[2], ARGV[i])
    redis.call('ZADD', KEYS[2], string.format('%.0f', due), ARGV[i])
    sooner = sooner or not before or due < tonumber(before)
  end
end
if sooner then
  redis.call('PUBLISH', KEYS[5], '')
end
return 1
