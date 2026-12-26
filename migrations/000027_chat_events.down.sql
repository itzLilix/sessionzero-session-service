DELETE FROM messages WHERE event IS NOT NULL;
ALTER TABLE messages
    DROP CONSTRAINT IF EXISTS chk_messages_sender_or_event,
    DROP COLUMN IF EXISTS event,
    ALTER COLUMN sender_id SET NOT NULL;
