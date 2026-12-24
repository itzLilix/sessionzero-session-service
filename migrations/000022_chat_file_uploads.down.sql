DROP INDEX IF EXISTS idx_message_attachments_unsent;
DROP INDEX IF EXISTS idx_message_attachments_chat;

DELETE FROM message_attachments;

ALTER TABLE message_attachments
    DROP COLUMN created_at,
    DROP COLUMN position,
    DROP COLUMN uploader_id,
    DROP COLUMN chat_id,
    ALTER COLUMN size_bytes DROP NOT NULL,
    ALTER COLUMN mime_type  DROP NOT NULL,
    ALTER COLUMN message_id SET NOT NULL,
    ADD COLUMN url TEXT NOT NULL;
