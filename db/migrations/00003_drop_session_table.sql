-- +goose Up
DROP TABLE IF EXISTS sessions;

-- +goose Down
-- Restore the schema at version 2; deleted session data cannot be recovered.
CREATE TABLE sessions
(
    token_hash BYTEA PRIMARY KEY NOT NULL,
    user_id    UUID              NOT NULL REFERENCES users (id),
    created_at TIMESTAMPTZ       NOT NULL DEFAULT now(),
    expires_at TIMESTAMPTZ       NOT NULL,
    revoked_at TIMESTAMPTZ       NULL,

    CONSTRAINT sessions_expiry_after_creation_check CHECK (expires_at > created_at)
);

CREATE INDEX idx_session_user_id ON sessions (user_id);
