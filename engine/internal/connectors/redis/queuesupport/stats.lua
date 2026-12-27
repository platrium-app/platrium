-- Counts messages.
-- KEYS: exists, due, body, tries, wake
-- Returns how many are due, and how many are hidden.
local time = redis.call('TIME')
local due = redis.call('ZCOUNT', KEYS[2], '-inf', string.format('%.0f', time[1] * 1000000 + time[2]))
return {due, redis.call('ZCARD', KEYS[2]) - due}
