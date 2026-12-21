-- Personal access tokens: long-lived credentials a user creates for scripts
-- and the CLI. Only the SHA-256 of a token is stored (see HashToken), plus its
-- first characters so the owner can tell tokens apart. expires_at is NULL for
-- a token that never expires.
CREATE TABLE api_tokens (
    id           BIGSERIAL PRIMARY KEY,
    user_id      BIGINT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name         TEXT NOT NULL,
    token_hash   TEXT NOT NULL UNIQUE,
    token_prefix TEXT NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at   TIMESTAMPTZ,
    last_used_at TIMESTAMPTZ,
    last_used_ip TEXT NOT NULL DEFAULT ''
);

CREATE INDEX idx_api_tokens_user ON api_tokens (user_id);
CREATE INDEX idx_api_tokens_expires_at ON api_tokens (expires_at) WHERE expires_at IS NOT NULL;

INSERT INTO audit_event_types (name) VALUES
    ('api_token.create'),
    ('api_token.revoke');
