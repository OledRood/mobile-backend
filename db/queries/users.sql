
-- name: CreateUser :one

INSERT INTO users (username, display_name, password_hash)
VALUES ($1, $2, $3)
RETURNING id, username, display_name, password_hash, created_at;



-- name: GetUserByID :one

SELECT id, username, display_name, password_hash, created_at
FROM users
WHERE id = $1;



-- name: GetUserByUsername :one
SELECT id, username, display_name, password_hash, created_at
FROM users
WHERE username = $1;


-- name: ReplacePasswordHashIfCurrent :execrows
UPDATE users
SET password_hash = sqlc.arg(new_hash)
WHERE id = sqlc.arg(user_id)
  AND password_hash = sqlc.arg(old_hash);