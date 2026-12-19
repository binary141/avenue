-- Audit types for an admin deleting and restoring a user account.
INSERT INTO audit_event_types (name) VALUES
    ('user.delete'),
    ('user.restore');
