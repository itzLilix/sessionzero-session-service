-- Measured by the sender's browser, like the dimensions, which videos have too.
-- NULL for anything it could not play.
ALTER TABLE message_attachments
    ADD COLUMN duration_ms INT;
