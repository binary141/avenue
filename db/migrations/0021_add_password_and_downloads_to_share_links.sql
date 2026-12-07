-- NULL means the link has no password. The hash is bcrypt and is never returned to clients.
ALTER TABLE share_links ADD COLUMN password_hash TEXT;
-- Counts downloads that started successfully. Not a count of distinct people.
ALTER TABLE share_links ADD COLUMN download_count BIGINT NOT NULL DEFAULT 0;
