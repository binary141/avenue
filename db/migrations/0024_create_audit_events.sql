-- Audit log of user and system actions. The allowed event types live in
-- audit_event_types, and audit_events.event_type_id references them. The names
-- must match the constants in the audit package; add new types in both places.
CREATE TABLE audit_event_types (
    id   BIGSERIAL PRIMARY KEY,
    name TEXT NOT NULL UNIQUE
);

INSERT INTO audit_event_types (name) VALUES
    ('user.login'),
    ('user.login_failed'),
    ('user.logout'),
    ('file.upload'),
    ('file.download'),
    ('file.rename'),
    ('file.move'),
    ('file.delete'),
    ('file.restore'),
    ('file.purge'),
    ('folder.create'),
    ('folder.rename'),
    ('folder.move'),
    ('folder.delete'),
    ('folder.restore'),
    ('folder.purge'),
    ('share_link.create'),
    ('share_link.update'),
    ('share_link.revoke'),
    ('share_link.access'),
    ('user_share.create'),
    ('user_share.update'),
    ('user_share.revoke');

-- user_id is NULL for actions with no signed-in user, such as anonymous
-- access through a share link or a failed login for an unknown account.
-- ip_address is empty when the client address is not known.
-- body holds event-specific detail (e.g. file ID, folder ID, share link token ID).
-- occurred_at is set by the caller, not the database, so it is the time the
-- action happened rather than the time the row was written.
CREATE TABLE audit_events (
    id            BIGSERIAL PRIMARY KEY,
    event_type_id BIGINT NOT NULL REFERENCES audit_event_types (id),
    user_id       BIGINT REFERENCES users (id) ON DELETE SET NULL,
    ip_address    TEXT NOT NULL DEFAULT '',
    body          JSONB NOT NULL DEFAULT '{}'::jsonb,
    occurred_at   TIMESTAMPTZ NOT NULL
);

-- Most reads filter by user or type and then by time range, newest first.
CREATE INDEX idx_audit_events_user_time ON audit_events (user_id, occurred_at);
CREATE INDEX idx_audit_events_type_time ON audit_events (event_type_id, occurred_at);
CREATE INDEX idx_audit_events_time ON audit_events (occurred_at);
