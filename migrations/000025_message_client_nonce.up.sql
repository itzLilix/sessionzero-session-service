-- Made up by the sender's client for each message, so that sending one again
-- when the confirmation was lost does not save it twice. NULL for messages of
-- clients that do not send it. A deleted message no longer counts: sending it
-- again is then a new message.
ALTER TABLE messages
    ADD COLUMN client_nonce UUID;

CREATE UNIQUE INDEX uq_messages_client_nonce
    ON messages (chat_id, sender_id, client_nonce)
    WHERE client_nonce IS NOT NULL AND deleted_at IS NULL;
