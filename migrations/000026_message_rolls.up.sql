-- A dice roll made by the server: the formula, every die and the total
-- (dtos.Roll). NULL for other messages.
ALTER TABLE messages
    ADD COLUMN roll JSONB;
