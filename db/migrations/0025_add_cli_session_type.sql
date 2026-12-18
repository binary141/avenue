-- Adds the 'cli' client type used by avenue-cli, so its sessions are recorded
-- as CLI sessions and get the CLI session window.
INSERT INTO session_types (name) VALUES ('cli');
