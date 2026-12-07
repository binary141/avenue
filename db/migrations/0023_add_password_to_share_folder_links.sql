-- NULL means the link has no password. The hash is bcrypt and is never returned to clients.
ALTER TABLE share_folder_links ADD COLUMN password_hash TEXT;
