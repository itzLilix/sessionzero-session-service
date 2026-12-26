package infrastructure

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/itzLilix/sessionzero-shared/dtos"
	"github.com/jackc/pgx/v5"
)

// GetGeneralChat returns the general chat in effect for the session: its
// campaign's if it is tied, its own otherwise. The session's title is only
// returned for the former, where it has to be told from the others.
func (r *chatRepository) GetGeneralChat(ctx context.Context, sessionID string) (chatID, title string, err error) {
	err = execFromCtx(ctx, r.db).QueryRow(ctx, `
		SELECT c.id, CASE WHEN cs.campaign_id IS NULL THEN '' ELSE s.title END
		FROM sessions s
		LEFT JOIN campaign_sessions cs ON cs.session_id = s.id
		JOIN chats c ON c.kind = 'general' AND (
			c.campaign_id = cs.campaign_id
			OR (cs.campaign_id IS NULL AND c.session_id = s.id)
		)
		WHERE s.id = $1
	`, sessionID).Scan(&chatID, &title)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", ErrNotFound
	}
	if err != nil {
		return "", "", fmt.Errorf("get general chat: %w", err)
	}
	return chatID, title, nil
}

// SaveEvent adds a message from the system to the chat.
func (r *chatRepository) SaveEvent(ctx context.Context, chatID string, event *dtos.ChatEvent) (*dtos.MessagePayload, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return nil, fmt.Errorf("generate message id: %w", err)
	}
	// Not NOW(), which is the same for all events of a transaction.
	var createdAt time.Time
	err = execFromCtx(ctx, r.db).QueryRow(ctx, `
		WITH saved AS (
			INSERT INTO messages (id, chat_id, event, created_at)
			VALUES ($1, $2, $3, clock_timestamp())
			RETURNING chat_id, created_at
		), touched AS (
			UPDATE chats c SET last_message_at = saved.created_at
			FROM saved WHERE c.id = saved.chat_id
		)
		SELECT created_at FROM saved
	`, id.String(), chatID, event).Scan(&createdAt)
	if err != nil {
		return nil, fmt.Errorf("insert event: %w", err)
	}
	return &dtos.MessagePayload{ID: id.String(), Event: event, CreatedAt: createdAt}, nil
}
