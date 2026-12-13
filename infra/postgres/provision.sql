\getenv api_password api_password
\getenv worker_password worker_password
\getenv relay_password relay_password
\getenv maintenance_password maintenance_password

BEGIN;
SELECT format('CREATE ROLE %I LOGIN', name)
FROM (VALUES ('messenger_api'), ('messenger_worker'), ('messenger_relay'), ('messenger_maintenance')) AS roles(name)
WHERE NOT EXISTS (SELECT FROM pg_roles WHERE rolname = name)
\gexec
ALTER ROLE messenger_api PASSWORD :'api_password';
ALTER ROLE messenger_worker PASSWORD :'worker_password';
ALTER ROLE messenger_relay PASSWORD :'relay_password';
ALTER ROLE messenger_maintenance PASSWORD :'maintenance_password';

GRANT SELECT, INSERT ON users, chats, chat_members, messages, message_idempotency,
    messages_attachments, attachments, attachment_jobs TO messenger_api;
GRANT SELECT ON attachment_variants TO messenger_api;
GRANT UPDATE (password_hash) ON users TO messenger_api;
GRANT UPDATE (staging_key) ON attachments TO messenger_api;
GRANT DELETE ON message_idempotency TO messenger_api;
GRANT INSERT ON outbox TO messenger_api;

GRANT SELECT, UPDATE ON attachments, attachment_jobs TO messenger_worker;
GRANT SELECT, INSERT, UPDATE ON attachment_attempts TO messenger_worker;
GRANT SELECT, INSERT ON attachment_variants TO messenger_worker;
GRANT INSERT ON outbox TO messenger_worker;

GRANT SELECT ON attachments, attachment_jobs TO messenger_relay;
GRANT UPDATE (lease_until) ON attachment_jobs TO messenger_relay;
GRANT SELECT, INSERT ON outbox TO messenger_relay;
GRANT UPDATE (sent_at) ON outbox TO messenger_relay;

GRANT SELECT, UPDATE ON attachments, attachment_jobs TO messenger_maintenance;
GRANT SELECT, UPDATE ON attachment_attempts TO messenger_maintenance;
GRANT SELECT ON attachment_variants TO messenger_maintenance;
GRANT SELECT, INSERT ON attachment_replays TO messenger_maintenance;
GRANT INSERT ON outbox TO messenger_maintenance;
COMMIT;
