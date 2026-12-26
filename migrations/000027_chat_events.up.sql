-- Messages from the system about what happened (dtos.ChatEvent): they have an
-- event instead of a sender.
ALTER TABLE messages
    ADD COLUMN event JSONB,
    ALTER COLUMN sender_id DROP NOT NULL,
    ADD CONSTRAINT chk_messages_sender_or_event CHECK ((sender_id IS NULL) = (event IS NOT NULL));
