DROP INDEX uq_messages_client_nonce;
ALTER TABLE messages
    DROP COLUMN client_nonce;
