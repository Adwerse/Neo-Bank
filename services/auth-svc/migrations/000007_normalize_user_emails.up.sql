-- Emails are stored trimmed and lower-cased (see normalizeEmail in
-- email.go). Rows written before that rule are normalized here, and the
-- CHECK keeps any future write path from storing a mixed-case address,
-- which would quietly reintroduce "two accounts for one mailbox".
--
-- If a dev database already holds two rows that differ only by case, the
-- UPDATE fails on the UNIQUE constraint. That is deliberate: picking which
-- account survives is not something a migration should decide. On a dev
-- stack, `docker compose down -v` resets the data.
UPDATE users SET email = lower(btrim(email)) WHERE email <> lower(btrim(email));

ALTER TABLE users ADD CONSTRAINT users_email_normalized CHECK (email = lower(btrim(email)));
