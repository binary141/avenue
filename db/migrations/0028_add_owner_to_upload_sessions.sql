-- owner_id is whose quota an in-flight upload counts against: the uploader for
-- their own drive, or the folder's owner for a folder shared with them. Open
-- sessions reserve their total_size against it, so many unfinished uploads
-- can't together exceed the owner's quota on disk.
ALTER TABLE upload_sessions ADD COLUMN owner_id BIGINT REFERENCES users(id);

-- Sessions started before this migration recorded no owner. Counting them
-- against their uploader is right for uploads into their own drive, and those
-- sessions expire within UPLOAD_SESSION_RETENTION anyway.
UPDATE upload_sessions SET owner_id = user_id;

ALTER TABLE upload_sessions ALTER COLUMN owner_id SET NOT NULL;

CREATE INDEX idx_upload_sessions_owner_id ON upload_sessions (owner_id);
CREATE INDEX idx_upload_sessions_user_id ON upload_sessions (user_id);
