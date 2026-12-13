-- name: CreateChat :one
INSERT INTO chats (title)
VALUES ($1)
RETURNING id, title, created_at;


-- name: GetChatByID :one

SELECT c.id, c.title, c.created_at, array_agg(cm.user_id)::uuid[] AS member_ids
FROM chats c
         JOIN chat_members cm ON cm.chat_id = c.id
WHERE c.id = $1
GROUP BY c.id;


-- name: GetChatsByUserID :many
SELECT c.id, c.title, c.created_at, array_agg(cm.user_id)::uuid[] AS member_ids
FROM chats c
         JOIN chat_members cm ON cm.chat_id = c.id
WHERE EXISTS (SELECT 1
              FROM chat_members membership
              WHERE membership.chat_id = c.id
                AND membership.user_id = sqlc.arg(user_id))
  AND (
    sqlc.narg(after_created_at)::timestamptz IS NULL
        OR (c.created_at, c.id) >
           (
            sqlc.narg(after_created_at)::timestamptz,
            sqlc.narg(after_id)::uuid
               )
    )
GROUP BY c.id
ORDER BY c.created_at ASC, c.id ASC
LIMIT sqlc.arg(limit_count);