-- 0 means no limit. A positive value stops the link serving downloads once download_count reaches it.
ALTER TABLE share_links ADD COLUMN max_downloads BIGINT NOT NULL DEFAULT 0;
