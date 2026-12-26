-- Removes messages. One that somebody else received meanwhile is left alone.
-- KEYS: exists, due, body, tries, wake
-- ARGV: the ID and the number of tries of each message
for i = 1, #ARGV, 2 do
  if redis.call('HGET', KEYS[4], ARGV[i]) == ARGV[i + 1] then
    redis.call('ZREM', KEYS[2], ARGV[i])
    redis.call('HDEL', KEYS[3], ARGV[i])
    redis.call('HDEL', KEYS[4], ARGV[i])
  end
end
return 1
