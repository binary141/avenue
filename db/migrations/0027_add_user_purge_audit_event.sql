-- Audit type for an admin permanently deleting a soft-deleted user now.
INSERT INTO audit_event_types (name) VALUES
    ('user.purge');
