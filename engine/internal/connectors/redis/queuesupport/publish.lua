-- Adds a message that can be received at once. A queue that is gone is made again.
-- KEYS: exists, due, body, tries, wake
-- ARGV: message ID, text
local time = redis.call('TIME')
redis.call('SET', KEYS[1], '1')
redis.call('HSET', KEYS[3], ARGV[1], ARGV[2])
redis.call('ZADD', KEYS[2], string.format('%.0f', time[1] * 1000000 + time[2]), ARGV[1])
redis.call('PUBLISH', KEYS[5], '')
return 1
