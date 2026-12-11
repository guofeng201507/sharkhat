-- SharkHat fork: the break-glass local user seeded by 0029 still carries the
-- pre-rebrand name. Rename it once so fresh installs and test databases match
-- the console (which signs in as SharkHat). An installation that was already
-- renamed is left unchanged.
UPDATE users SET username = 'SharkHat', updated_at = now()
WHERE lower(username) = 'artex'
  AND NOT EXISTS (SELECT 1 FROM users WHERE lower(username) = 'sharkhat');
