-- Single-use links to download one file, for clients that can only start a
-- download by navigating to a URL and have no session cookie (the mobile
-- app's web build). They replace putting the session token itself in the
-- URL. Only a SHA-256 hash of each token is stored, as for sessions.
CREATE TABLE IF NOT EXISTS download_links (
    token_hash TEXT PRIMARY KEY,
    user_id    BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    file_id    BIGINT NOT NULL REFERENCES files(id) ON DELETE CASCADE,
    expires_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- The session sweeper deletes links that expired unused.
CREATE INDEX IF NOT EXISTS idx_download_links_expires_at ON download_links (expires_at);
