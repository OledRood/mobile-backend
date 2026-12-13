-- +goose Up
CREATE TABLE users
(
    id            uuid PRIMARY KEY   NOT NULL DEFAULT gen_random_uuid(),
    username      VARCHAR(32) UNIQUE NOT NULL,
    display_name  VARCHAR(100)       NOT NULL,
    password_hash TEXT               NOT NULL,
    created_at    TIMESTAMPTZ        NOT NULL,

    CONSTRAINT users_username_format_check CHECK (username COLLATE "C" ~ '^[a-z0-9_]{3,32}$'),
    CONSTRAINT users_display_name_length_check CHECK (char_length(display_name) BETWEEN 1 AND 100),
    CONSTRAINT users_display_name_not_blank_check CHECK (char_length(btrim(display_name)) > 0),
    CONSTRAINT users_password_hash_not_empty_check CHECK (char_length(password_hash) > 0)

);



CREATE TABLE chats
(
    id         UUID PRIMARY KEY NOT NULL DEFAULT gen_random_uuid(),
    title      VARCHAR(100)     NOT NULL,
    created_at TIMESTAMPTZ      NOT NULL,

    CONSTRAINT chats_title_length_check CHECK (char_length(title) BETWEEN 1 AND 100 ),
    CONSTRAINT chats_title_not_blank_check CHECK (char_length(btrim(title)) > 0)

);

CREATE TABLE chat_members
(
    chat_id UUID NOT NULL REFERENCES chats (id),
    user_id UUID NOT NULL REFERENCES users (id),

    PRIMARY KEY (chat_id, user_id)
);

CREATE INDEX idx_user_chat_id ON chat_members (user_id, chat_id);


CREATE TABLE messages
(
    id         UUID PRIMARY KEY NOT NULL DEFAULT gen_random_uuid(),
    chat_id    UUID             NOT NULL,
    sender_id  UUID             NOT NULL,
    text       TEXT             NOT NULL,
    created_at TIMESTAMPTZ      NOT NULL,

    FOREIGN KEY (chat_id, sender_id)
        REFERENCES chat_members (chat_id, user_id),

    CONSTRAINT messages_text_length_check CHECK (char_length(text) BETWEEN 1 AND 4000),
    CONSTRAINT messages_text_not_blank_check CHECK (char_length(btrim(text)) > 0)
);

CREATE INDEX idx_messages_chat_created_id ON messages (chat_id, created_at, id);


CREATE TABLE sessions
(
    token_hash BYTEA PRIMARY KEY NOT NULL,
    user_id    UUID              NOT NULL REFERENCES users (id),
    created_at TIMESTAMPTZ       NOT NULL,
    expires_at TIMESTAMPTZ       NOT NULL,
    revoked_at TIMESTAMPTZ       NULL,

    CONSTRAINT sessions_expiry_after_creation_check CHECK (expires_at > created_at)
);

CREATE INDEX idx_session_user_id ON sessions (user_id);


-- +goose Down

DROP TABLE IF EXISTS sessions;
DROP TABLE IF EXISTS messages;
DROP TABLE IF EXISTS chat_members;
DROP TABLE IF EXISTS chats;
DROP TABLE IF EXISTS users;
