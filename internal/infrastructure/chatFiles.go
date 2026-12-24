package infrastructure

import (
	"context"
	"errors"
	"fmt"

	"github.com/itzLilix/sessionzero-shared/dtos"
	"github.com/jackc/pgx/v5"
)

type AddAttachmentParams struct {
	ID         string
	ChatID     string
	UploaderID string
	FileName   string
	MIMEType   string
	SizeBytes  int64
}

// AddAttachment records an uploaded file, which no message carries yet.
func (r *chatRepository) AddAttachment(ctx context.Context, p *AddAttachmentParams) error {
	_, err := execFromCtx(ctx, r.db).Exec(ctx, `
		INSERT INTO message_attachments (id, chat_id, uploader_id, name, mime_type, size_bytes)
		VALUES ($1, $2, $3, $4, $5, $6)
	`, p.ID, p.ChatID, p.UploaderID, p.FileName, p.MIMEType, p.SizeBytes)
	if err != nil {
		return fmt.Errorf("insert attachment: %w", err)
	}
	return nil
}

// GetSentAttachment finds a file of the chat by id. Files that were not sent,
// or whose message was deleted, are not found.
func (r *chatRepository) GetSentAttachment(ctx context.Context, chatID, fileID string) (*dtos.Attachment, error) {
	var a dtos.Attachment
	err := execFromCtx(ctx, r.db).QueryRow(ctx, `
		SELECT a.id, a.name, a.mime_type, a.size_bytes
		FROM message_attachments a
		JOIN messages m ON m.id = a.message_id
		WHERE a.id = $1 AND a.chat_id = $2 AND m.deleted_at IS NULL
	`, fileID, chatID).Scan(&a.ID, &a.FileName, &a.MIMEType, &a.SizeBytes)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get attachment: %w", err)
	}
	return &a, nil
}

// DeleteUnsentAttachment forgets a file its uploader decided not to send.
func (r *chatRepository) DeleteUnsentAttachment(ctx context.Context, chatID, fileID, uploaderID string) error {
	tag, err := execFromCtx(ctx, r.db).Exec(ctx, `
		DELETE FROM message_attachments
		WHERE id = $1 AND chat_id = $2 AND uploader_id = $3 AND message_id IS NULL
	`, fileID, chatID, uploaderID)
	if err != nil {
		return fmt.Errorf("delete attachment: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// attachToMessage gives the sender's uploaded files to the message, in the
// given order. A file that is someone else's, from another chat or already sent
// fails the whole message.
func attachToMessage(ctx context.Context, tx pgx.Tx, messageID string, in *SaveMessageParams) ([]dtos.Attachment, error) {
	attachments := make([]dtos.Attachment, 0, len(in.AttachmentIDs))
	for i, id := range in.AttachmentIDs {
		var a dtos.Attachment
		err := tx.QueryRow(ctx, `
			UPDATE message_attachments
			SET message_id = $1, position = $2
			WHERE id = $3 AND chat_id = $4 AND uploader_id = $5 AND message_id IS NULL
			RETURNING id, name, mime_type, size_bytes
		`, messageID, i, id, in.ChatID, in.SenderID).Scan(&a.ID, &a.FileName, &a.MIMEType, &a.SizeBytes)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrInvalidData
		}
		if err != nil {
			return nil, fmt.Errorf("attach file: %w", err)
		}
		attachments = append(attachments, a)
	}
	return attachments, nil
}
