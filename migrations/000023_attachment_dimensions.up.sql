-- Lets clients lay an image out before it loads. Measured by the sender's
-- browser and used for display only; NULL for anything but images.
ALTER TABLE message_attachments
    ADD COLUMN width  INT,
    ADD COLUMN height INT;
