-- +goose Up
ALTER TABLE messages
    DROP CONSTRAINT messages_text_length_check,
    DROP CONSTRAINT messages_text_not_blank_check;

ALTER TABLE messages
    ADD CONSTRAINT messages_text_length_check
    CHECK (char_length(text) <= 4000);

-- +goose Down
ALTER TABLE messages
    DROP CONSTRAINT messages_text_length_check;

ALTER TABLE messages
    ADD CONSTRAINT messages_text_length_check
        CHECK (char_length(text) BETWEEN 1 AND 4000),
    ADD CONSTRAINT messages_text_not_blank_check
        CHECK (char_length(btrim(text)) > 0);