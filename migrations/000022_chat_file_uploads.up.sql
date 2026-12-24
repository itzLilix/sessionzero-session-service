-- Attachments are uploaded before the message that carries them, so until it is
-- sent they have no message. Links given by clients, the only kind stored so
-- far, are dropped: files are served by id, with an access check.
DELETE FROM message_attachments;

ALTER TABLE message_attachments
    DROP COLUMN url,
    ALTER COLUMN message_id DROP NOT NULL,
    ALTER COLUMN mime_type  SET NOT NULL,
    ALTER COLUMN size_bytes SET NOT NULL,
    ADD COLUMN chat_id     UUID        NOT NULL REFERENCES chats (id) ON DELETE CASCADE,
    ADD COLUMN uploader_id UUID        NOT NULL,             -- bare UUID, no FK
    ADD COLUMN position    SMALLINT    NOT NULL DEFAULT 0,   -- order within the message
    ADD COLUMN created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW();

CREATE INDEX idx_message_attachments_chat   ON message_attachments (chat_id);
CREATE INDEX idx_message_attachments_unsent ON message_attachments (created_at) WHERE message_id IS NULL;
