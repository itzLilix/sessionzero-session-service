package infrastructure

import (
	"context"
	"errors"
	"fmt"
	"time"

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
	Width      *int
	Height     *int
	DurationMs *int
}

// AddAttachment records an uploaded file, which no message carries yet.
func (r *chatRepository) AddAttachment(ctx context.Context, p *AddAttachmentParams) error {
	_, err := execFromCtx(ctx, r.db).Exec(ctx, `
		INSERT INTO message_attachments (id, chat_id, uploader_id, name, mime_type, size_bytes, width, height, duration_ms)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
	`, p.ID, p.ChatID, p.UploaderID, p.FileName, p.MIMEType, p.SizeBytes, p.Width, p.Height, p.DurationMs)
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
		SELECT a.id, a.name, a.mime_type, a.size_bytes, a.width, a.height, a.duration_ms
		FROM message_attachments a
		JOIN messages m ON m.id = a.message_id
		WHERE a.id = $1 AND a.chat_id = $2 AND m.deleted_at IS NULL
	`, fileID, chatID).Scan(&a.ID, &a.FileName, &a.MIMEType, &a.SizeBytes, &a.Width, &a.Height, &a.DurationMs)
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
			RETURNING id, name, mime_type, size_bytes, width, height, duration_ms
		`, messageID, i, id, in.ChatID, in.SenderID).Scan(&a.ID, &a.FileName, &a.MIMEType, &a.SizeBytes, &a.Width, &a.Height, &a.DurationMs)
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

// attachmentSummary is an expression giving the dtos.AttachmentSummary of the
// message with this id, or NULL if it has no files.
func attachmentSummary(messageID string) string {
	return `(
		SELECT jsonb_build_object(
			'count', COUNT(*),
			'kind', CASE WHEN COUNT(DISTINCT k.kind) = 1 THEN MIN(k.kind) ELSE 'file' END,
			'fileName', CASE WHEN COUNT(*) = 1 THEN MIN(ma.name) END
		)
		FROM message_attachments ma
		CROSS JOIN LATERAL (
			SELECT CASE
				WHEN split_part(ma.mime_type, '/', 1) IN ('image', 'video', 'audio')
				THEN split_part(ma.mime_type, '/', 1)
				ELSE 'file'
			END AS kind
		) k
		WHERE ma.message_id = ` + messageID + `
		HAVING COUNT(*) > 0
	)`
}

// DeleteUnsentAttachments forgets the files uploaded before the given time that
// no message carries.
func (r *chatRepository) DeleteUnsentAttachments(ctx context.Context, before time.Time) error {
	_, err := execFromCtx(ctx, r.db).Exec(ctx, `
		DELETE FROM message_attachments WHERE message_id IS NULL AND created_at < $1
	`, before)
	if err != nil {
		return fmt.Errorf("delete unsent attachments: %w", err)
	}
	return nil
}

// ListKnownAttachments tells which of the ids are those of attachments.
func (r *chatRepository) ListKnownAttachments(ctx context.Context, ids []string) ([]string, error) {
	rows, err := execFromCtx(ctx, r.db).Query(ctx, `
		SELECT id::text FROM message_attachments WHERE id = ANY($1::uuid[])
	`, ids)
	if err != nil {
		return nil, fmt.Errorf("list known attachments: %w", err)
	}
	known, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("list known attachments: %w", err)
	}
	return known, nil
}
