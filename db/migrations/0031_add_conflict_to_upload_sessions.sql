-- What to do if the destination already holds a file with the upload's name
-- once it completes: keep_both, replace or fail (see sdk.ConflictStrategy).
-- Sessions that started before this migration keep both, as uploads always did.
ALTER TABLE upload_sessions ADD COLUMN conflict TEXT NOT NULL DEFAULT 'keep_both';
