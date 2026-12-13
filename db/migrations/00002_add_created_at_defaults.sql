-- +goose Up
ALTER TABLE users
    ALTER COLUMN created_at SET DEFAULT now();
ALTER TABLE chats
    ALTER COLUMN created_at SET DEFAULT now();
ALTER TABLE messages
    ALTER COLUMN created_at SET DEFAULT now();
ALTER TABLE sessions
    ALTER COLUMN created_at SET DEFAULT now();

-- +goose Down

ALTER TABLE sessions
    ALTER COLUMN created_at DROP DEFAULT;
ALTER TABLE messages
    ALTER COLUMN created_at DROP DEFAULT;
ALTER TABLE chats
    ALTER COLUMN created_at DROP DEFAULT;
ALTER TABLE users
    ALTER COLUMN created_at DROP DEFAULT;
