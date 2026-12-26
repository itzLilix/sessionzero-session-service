package infrastructure

import (
	"context"
	"errors"
	"fmt"
	"time"

	sq "github.com/Masterminds/squirrel"
	"github.com/google/uuid"
	"github.com/itzLilix/sessionzero-shared/dtos"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type chatRepository struct {
	db   *pgxpool.Pool
	psql sq.StatementBuilderType
}

func NewChatRepository(db *pgxpool.Pool, psql sq.StatementBuilderType) *chatRepository {
	return &chatRepository{
		db:   db,
		psql: psql,
	}
}

type SaveMessageParams struct {
	ChatID string
	SenderID string
	Body string
	AttachmentIDs []string
	MentionedUserIDs []string
	ReplyTo *dtos.ReplySnippet
	Roll *dtos.Roll
	ClientNonce *string // UUID
}

type ListMessagesParams struct {
	ChatID string
	Before *string // exclusive cursor: return messages with id < Before
	Limit  int
}

type EditMessageParams struct {
	ChatID           string
	MessageID        string
	Body             string
	MentionedUserIDs []string
}

func (r *chatRepository) InitGeneralChat(ctx context.Context, roomID string, scope dtos.SessionType) error {
	var (
		scopeCol string
		scopeTable string
	)

	switch scope {
		case dtos.CampaignType:
			scopeCol = "campaign_id"
			scopeTable = "campaigns"
		case dtos.OneshotType:
			scopeCol = "session_id"
			scopeTable = "sessions"
		default:
			return fmt.Errorf("initialize general chat: unknown scope %v", scope)
	}

	insert := r.psql.
		Insert("chats").
		Columns(scopeCol, "kind").
		Values(roomID, dtos.ChatGeneralKind)

	if scope == dtos.OneshotType {
		insert = insert.Suffix(`
			ON CONFLICT (session_id)
			WHERE kind = 'general' AND session_id IS NOT NULL
			DO UPDATE
				SET archived_at = NULL
			RETURNING id
		`)
	} else {
		insert = insert.Suffix("RETURNING id")
	}

	query, args, err := insert.ToSql()
	if err != nil {
		return fmt.Errorf("build init general chat query: %w", err)
	}

	db := execFromCtx(ctx, r.db)

	var chatID string
	if err := db.QueryRow(ctx, query, args...).Scan(&chatID); err != nil {
		return fmt.Errorf("initialize general chat: %w", err)
	}

	_, err = db.Exec(ctx, fmt.Sprintf(`
		INSERT INTO chat_members (chat_id, user_id, role)
		SELECT $1, master_id, 'owner'
		FROM %s
		WHERE id = $2
		ON CONFLICT (chat_id, user_id) DO NOTHING
		`, scopeTable), chatID, roomID)

	if err != nil {
		return fmt.Errorf("ensure owner membership: %w", err)
	}

	err = r.InitChatPermissions(ctx, chatID)
	if err != nil {
		return fmt.Errorf("initialize chat permissions: %w", err)
	}

	return nil
}

func (r *chatRepository) ListSessionChats(ctx context.Context, sessionID, userID string) ([]dtos.ChatSummary, error) {
	query, args, err := r.psql.
		Select(
			"c.id", "c.session_id", "c.campaign_id", "c.kind",
			"c.title", "c.picture_url", 
			"c.last_message_at", "c.created_at",
			"c.dm_user_low", "c.dm_user_high",
			"lm.sender_id", "lm.body", "lm.attachments", "lm.roll", "lm.event",
		).
		Prefix(`WITH scope AS (SELECT campaign_id FROM campaign_sessions WHERE session_id = ?)`, sessionID).
		From("chats c").
		LeftJoin("scope ON true").
		LeftJoin(`LATERAL (
			SELECT
				COALESCE(m.sender_id::text, '') AS sender_id,
				m.body,
				` + attachmentSummary("m.id") + ` AS attachments,
				m.roll,
				m.event
			FROM messages m
			WHERE m.chat_id = c.id AND m.deleted_at IS NULL
			ORDER BY m.id DESC
			LIMIT 1
		) lm ON true`).
		Where(sq.Expr(`
			((
				c.session_id = ? AND c.archived_at IS NULL
				AND EXISTS (SELECT 1 FROM chat_members cm WHERE cm.chat_id = c.id AND cm.user_id = ?)
			)
			OR (
				scope.campaign_id IS NOT NULL
				AND (
					c.campaign_id = scope.campaign_id
					OR EXISTS (
						SELECT 1 FROM campaign_chat_attachments cca
						WHERE cca.campaign_id = scope.campaign_id AND cca.chat_id = c.id
					)
				)
				AND (
					EXISTS (SELECT 1 FROM chat_members cm WHERE cm.chat_id = c.id AND cm.user_id = ?)
					OR (
						c.kind = 'general'
						AND EXISTS (
							SELECT 1
							FROM campaign_sessions cs
							JOIN session_players sp ON sp.session_id = cs.session_id
							WHERE cs.campaign_id = scope.campaign_id
							  AND sp.player_id = ?
							  AND sp.status = 'active'
						)
					)
				)
			))`,
			sessionID, userID, userID, userID,
		)).
		// A direct chat stays out of the other side's list until it is used.
		Where(`(c.kind <> 'direct' OR c.last_message_at IS NOT NULL
			OR c.created_by IS NULL OR c.created_by = ?)`, userID).
		OrderBy("COALESCE(c.last_message_at, c.created_at) DESC").
		ToSql()
	if err != nil {
		return nil, fmt.Errorf("build list session chats query: %w", err)
	}

	rows, err := execFromCtx(ctx, r.db).Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list session chats: %w", err)
	}
	defer rows.Close()

	var out []dtos.ChatSummary
	for rows.Next() {
		var c dtos.ChatSummary
		var dmLow, dmHigh *string
		var lmSender, lmBody *string
		var lmAttachments *dtos.AttachmentSummary
		var lmRoll *dtos.RollSummary
		var lmEvent *dtos.ChatEvent

		if err := rows.Scan(
			&c.ID, &c.SessionID, &c.CampaignID, &c.Kind,
			&c.Title, &c.PictureURL, 
			&c.LastMessageAt, &c.CreatedAt,
			&dmLow, &dmHigh,
			&lmSender, &lmBody, &lmAttachments, &lmRoll, &lmEvent,
		); err != nil {
			return nil, fmt.Errorf("scan chat summary: %w", err)
		}

		if c.Kind == dtos.ChatDirectKind {
			if dmLow != nil && *dmLow == userID {
				c.OtherUserID = dmHigh
			} else {
				c.OtherUserID = dmLow
			}
		}

		if lmSender != nil {
			c.LastMessage = &dtos.ChatLastMessage{
				SenderID:      *lmSender,
				Body:          lmBody,
				Attachments:   lmAttachments,
				Roll:          lmRoll,
				Event:         lmEvent,
			}
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate chat summaries: %w", err)
	}
	return out, nil
}

func (r *chatRepository) InitChatPermissions(ctx context.Context, chatID string) error {
	query, args, err := r.psql.
		Insert("chat_role_permissions").
		Columns(
			"chat_id",
			"role",
		).
		Values(
			chatID,
			dtos.ChatMemberRole,
		).
		Values(
			chatID,
			dtos.ChatAdminRole,
		).
		Suffix("ON CONFLICT (chat_id, role) DO NOTHING").
		ToSql()

	if err != nil {
		return fmt.Errorf("build init chat permissions query: %w", err)
	}

	if _, err := execFromCtx(ctx, r.db).Exec(ctx, query, args...); err != nil {
		return fmt.Errorf("init chat permissions: %w", err)
	}

	return nil
}

func (r *chatRepository) ListChatMembers(ctx context.Context, chatID string) ([]dtos.ChatMember, error) {
	query, args, err := r.psql.
		Select(
			"cm.user_id", "cm.role", "cm.joined_at", "cm.last_read_id",
		).
		From("chat_members cm").
		Where(sq.Eq{"cm.chat_id": chatID}).
		OrderBy("cm.joined_at ASC").
		ToSql()

	if err != nil {
		return nil, fmt.Errorf("build list chat members query: %w", err)
	}

	rows, err := execFromCtx(ctx, r.db).Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list chat members: %w", err)
	}

	defer rows.Close()

	var members []dtos.ChatMember
	for rows.Next() {
		var m dtos.ChatMember
		if err := rows.Scan(&m.UserID, &m.Role, &m.JoinedAt, &m.LastReadID); err != nil {
			return nil, fmt.Errorf("scan chat member: %w", err)
		}
		members = append(members, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate chat members: %w", err)
	}
	return members, nil
}

// CanAccessChat applies the same visibility rules as ListSessionChats: chat
// members, plus active players of any session in the campaign for general chats
// that belong to the campaign or are attached to it. Keep the two in sync.
func (r *chatRepository) CanAccessChat(ctx context.Context, chatID, userID string) (bool, error) {
	query, args, err := r.psql.
		Select("c.id").
		From("chats c").
		Where(sq.Eq{"c.id": chatID}).
		Where(sq.Or{
			sq.Expr("EXISTS (SELECT 1 FROM chat_members cm WHERE cm.chat_id = c.id AND cm.user_id = ?)", userID),
			sq.And{
				sq.Eq{"c.kind": dtos.ChatGeneralKind},
				sq.Expr(`EXISTS (
					SELECT 1
					FROM campaign_sessions cs
					JOIN session_players sp ON sp.session_id = cs.session_id
					WHERE sp.player_id = ?
					  AND sp.status = ?
					  AND (
						cs.campaign_id = c.campaign_id
						OR EXISTS (
							SELECT 1 FROM campaign_chat_attachments cca
							WHERE cca.campaign_id = cs.campaign_id AND cca.chat_id = c.id
						)
					  )
				)`, userID, dtos.PlayerActive),
			},
		}).
		ToSql()
	if err != nil {
		return false, fmt.Errorf("build chat access query: %w", err)
	}

	var id string
	if err := execFromCtx(ctx, r.db).QueryRow(ctx, query, args...).Scan(&id); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return false, fmt.Errorf("query chat access: %w", err)
	}
	return true, nil
}

// writableChat is false for an archived chat and for a direct chat one side of
// which has left: both are read-only.
const writableChat = `(c.archived_at IS NULL AND (
	c.kind <> 'direct' OR (SELECT COUNT(*) FROM chat_members WHERE chat_id = c.id) = 2
))`

// CanWrite reports whether the user may change anything in the chat: they have
// to be its member, and the chat must not be read-only.
func (r *chatRepository) CanWrite(ctx context.Context, chatID, userID string) (bool, error) {
	var ok bool
	err := execFromCtx(ctx, r.db).QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM chat_members cm
			JOIN chats c ON c.id = cm.chat_id
			WHERE cm.chat_id = $1 AND cm.user_id = $2 AND `+writableChat+`
		)
	`, chatID, userID).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("query chat write access: %w", err)
	}
	return ok, nil
}

func (r *chatRepository) GetSendPermission(ctx context.Context, chatID, userID string) (bool, error) {
	query, args, err := r.psql.
		Select("COALESCE(crp.can_send_messages, cm.role = 'owner')").
		From("chat_members cm").
		LeftJoin("chat_role_permissions crp ON crp.chat_id = cm.chat_id AND crp.role = cm.role").
		Where(sq.Eq{
			"cm.chat_id": chatID,
			"cm.user_id": userID,
		}).
		ToSql()
	if err != nil {
		return false, fmt.Errorf("build send-permission query: %w", err)
	}

	var canSend bool
	if err := r.db.QueryRow(ctx, query, args...).Scan(&canSend); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, ErrNotFound
		}
		return false, fmt.Errorf("query send permission: %w", err)
	}
	return canSend, nil
}

func (r *chatRepository) GetReplySnippet(ctx context.Context, chatID, messageID string) (*dtos.ReplySnippet, error) {
	query, args, err := r.psql.
		Select(
			"COALESCE(sender_id::text, '')",
			"deleted_at",
			"CASE WHEN deleted_at IS NULL THEN LEFT(body, 200) END",
			attachmentSummary("messages.id"),
			"CASE WHEN deleted_at IS NULL THEN roll END",
			"event",
		).
		From("messages").
		Where(sq.Eq{"id": messageID, "chat_id": chatID}).
		ToSql()
	if err != nil {
		return nil, fmt.Errorf("build reply-snippet query: %w", err)
	}

	var (
		senderID  string
		deletedAt *time.Time
		preview   *string
		attachments *dtos.AttachmentSummary
		roll      *dtos.RollSummary
		event     *dtos.ChatEvent
	)
	if err := r.db.QueryRow(ctx, query, args...).Scan(&senderID, &deletedAt, &preview, &attachments, &roll, &event); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("query reply snippet: %w", err)
	}

	snippet := &dtos.ReplySnippet{MessageID: messageID, SenderID: senderID, Attachments: attachments, Roll: roll, Event: event, Deleted: deletedAt != nil}
	if preview != nil {
		snippet.ContentPreview = *preview
	}
	return snippet, nil
}

// SaveMessage saves the message, unless the sender already has one with this
// nonce in the chat: then it returns that one, marked as repeated.
func (r *chatRepository) SaveMessage(ctx context.Context, in *SaveMessageParams) (*dtos.MessagePayload, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return nil, fmt.Errorf("generate message id: %w", err)
	}

	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx) // no-op once committed

	var replyToID *string
	if in.ReplyTo != nil {
		replyToID = &in.ReplyTo.MessageID
	}

	insertMsg, args, err := r.psql.
		Insert("messages").
		Columns("id", "chat_id", "sender_id", "body", "reply_to_id", "client_nonce", "roll").
		Values(id.String(), in.ChatID, in.SenderID, in.Body, replyToID, in.ClientNonce, in.Roll).
		Suffix(`ON CONFLICT (chat_id, sender_id, client_nonce)
			WHERE client_nonce IS NOT NULL AND deleted_at IS NULL
			DO NOTHING
			RETURNING created_at`).
		ToSql()
	if err != nil {
		return nil, fmt.Errorf("build insert message query: %w", err)
	}

	var createdAt time.Time
	err = tx.QueryRow(ctx, insertMsg, args...).Scan(&createdAt)
	if errors.Is(err, pgx.ErrNoRows) {
		tx.Rollback(ctx) // frees the connection for the lookup
		return r.getRepeatedMessage(ctx, in)
	}
	if err != nil {
		return nil, fmt.Errorf("insert message: %w", err)
	}

	touchChat, args, err := r.psql.
		Update("chats").
		Set("last_message_at", createdAt).
		Where(sq.Eq{"id": in.ChatID}).
		ToSql()
	if err != nil {
		return nil, fmt.Errorf("build touch chat query: %w", err)
	}
	if _, err := tx.Exec(ctx, touchChat, args...); err != nil {
		return nil, fmt.Errorf("touch chat: %w", err)
	}

	attachments, err := attachToMessage(ctx, tx, id.String(), in)
	if err != nil {
		return nil, err
	}

	if len(in.MentionedUserIDs) > 0 {
		mentionBuilder := r.psql.Insert("message_mentions").Columns("message_id", "mentioned_user_id")
		for _, uid := range in.MentionedUserIDs {
			mentionBuilder = mentionBuilder.Values(id.String(), uid)
		}
		q, args, err := mentionBuilder.ToSql()
		if err != nil {
			return nil, fmt.Errorf("build insert mentions query: %w", err)
		}
		if _, err := tx.Exec(ctx, q, args...); err != nil {
			return nil, fmt.Errorf("insert mentions: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit tx: %w", err)
	}

	payload := &dtos.MessagePayload{
		ID:               id.String(),
		SenderID:         in.SenderID,
		Body:          in.Body,
		ReplyTo:          in.ReplyTo,
		Attachments:      attachments,
		Roll:             in.Roll,
		CreatedAt:        createdAt,
	}
	if in.ClientNonce != nil {
		payload.ClientNonce = *in.ClientNonce
	}
	return payload, nil
}

func (r *chatRepository) getRepeatedMessage(ctx context.Context, in *SaveMessageParams) (*dtos.MessagePayload, error) {
	var id string
	err := r.db.QueryRow(ctx, `
		SELECT id FROM messages
		WHERE chat_id = $1 AND sender_id = $2 AND client_nonce = $3 AND deleted_at IS NULL
	`, in.ChatID, in.SenderID, in.ClientNonce).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound // deleted just now
	}
	if err != nil {
		return nil, fmt.Errorf("find repeated message: %w", err)
	}

	payload, err := r.GetMessageByID(ctx, in.ChatID, id)
	if err != nil {
		return nil, err
	}
	payload.Repeated = true
	return payload, nil
}

func (r *chatRepository) ListMessages(ctx context.Context, p *ListMessagesParams) ([]dtos.MessagePayload, error) {
	qb := r.psql.
		Select(
			"m.id", "COALESCE(m.sender_id::text, '')", "m.body", "m.created_at", "m.edited_at", "COALESCE(m.client_nonce::text, '')", "m.roll", "m.event",
			"r.id", "COALESCE(r.sender_id::text, '')", "r.deleted_at",
			"CASE WHEN r.deleted_at IS NULL THEN LEFT(r.body, 200) END",
			attachmentSummary("r.id"),
			"CASE WHEN r.deleted_at IS NULL THEN r.roll END",
			"r.event",
		).
		From("messages m").
		LeftJoin("messages r ON r.id = m.reply_to_id").
		Where(sq.Eq{"m.chat_id": p.ChatID}).
		Where("m.deleted_at IS NULL").
		OrderBy("m.id DESC").
		Limit(uint64(p.Limit))

	if p.Before != nil {
		qb = qb.Where(sq.Lt{"m.id": *p.Before})
	}

	query, args, err := qb.ToSql()
	if err != nil {
		return nil, fmt.Errorf("build list messages query: %w", err)
	}

	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query messages: %w", err)
	}
	defer rows.Close()

	type scanned struct {
		id, senderID, body   string
		clientNonce          string
		createdAt            time.Time
		editedAt             *time.Time
		replyID, replySender *string
		replyDeletedAt       *time.Time
		replyPreview         *string
		replyAttachments     *dtos.AttachmentSummary
		roll                 *dtos.Roll
		replyRoll            *dtos.RollSummary
		event, replyEvent    *dtos.ChatEvent
	}

	var scannedRows []scanned
	for rows.Next() {
		var s scanned
		if err := rows.Scan(&s.id, &s.senderID, &s.body, &s.createdAt, &s.editedAt, &s.clientNonce, &s.roll, &s.event,
			&s.replyID, &s.replySender, &s.replyDeletedAt, &s.replyPreview, &s.replyAttachments, &s.replyRoll, &s.replyEvent); err != nil {
			return nil, fmt.Errorf("scan message row: %w", err)
		}
		scannedRows = append(scannedRows, s)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate message rows: %w", err)
	}
	if len(scannedRows) == 0 {
		return []dtos.MessagePayload{}, nil
	}

	ids := make([]string, len(scannedRows))
	for i, s := range scannedRows {
		ids[i] = s.id
	}

	attByMsg, err := r.batchAttachments(ctx, ids)
	if err != nil {
		return nil, err
	}

	out := make([]dtos.MessagePayload, len(scannedRows))
	for i, s := range scannedRows {
		payload := dtos.MessagePayload{
			ID:               s.id,
			SenderID:         s.senderID,
			Body:          	  s.body,
			Attachments:      attByMsg[s.id],
			Roll:             s.roll,
			Event:            s.event,
			CreatedAt:        s.createdAt,
			EditedAt:         s.editedAt,
			ClientNonce:      s.clientNonce,
		}
		if s.replyID != nil {
			payload.ReplyTo = &dtos.ReplySnippet{
				MessageID: *s.replyID,
				SenderID:  *s.replySender,
				Attachments: s.replyAttachments,
			Roll:      s.replyRoll,
				Event:     s.replyEvent,
				Deleted:   s.replyDeletedAt != nil,
			}
			if s.replyPreview != nil {
				payload.ReplyTo.ContentPreview = *s.replyPreview
			}
		}
		out[i] = payload
	}
	return out, nil
}

func (r *chatRepository) GetMessageByID(ctx context.Context, chatID, messageID string) (*dtos.MessagePayload, error) {
	qb := r.psql.
		Select(
			"m.id", "COALESCE(m.sender_id::text, '')", "m.body", "m.created_at", "m.edited_at", "COALESCE(m.client_nonce::text, '')", "m.roll", "m.event",
			"r.id", "COALESCE(r.sender_id::text, '')", "r.deleted_at",
			"CASE WHEN r.deleted_at IS NULL THEN LEFT(r.body, 200) END",
			attachmentSummary("r.id"),
			"CASE WHEN r.deleted_at IS NULL THEN r.roll END",
			"r.event",
		).
		From("messages m").
		LeftJoin("messages r ON r.id = m.reply_to_id").
		Where(sq.Eq{
			"m.id":         messageID,
			"m.deleted_at": nil,
			"m.chat_id": chatID,
		})

	query, args, err := qb.ToSql()
	if err != nil {
		return nil, fmt.Errorf("build get message query: %w", err)
	}

	var s struct {
		id, senderID, body   string
		clientNonce          string
		createdAt            time.Time
		editedAt             *time.Time
		replyID, replySender *string
		replyDeletedAt       *time.Time
		replyPreview         *string
		replyAttachments     *dtos.AttachmentSummary
		roll                 *dtos.Roll
		replyRoll            *dtos.RollSummary
		event, replyEvent    *dtos.ChatEvent
	}

	err = r.db.QueryRow(ctx, query, args...).Scan(
		&s.id,
		&s.senderID,
		&s.body,
		&s.createdAt,
		&s.editedAt,
		&s.clientNonce,
		&s.roll,
		&s.event,
		&s.replyID,
		&s.replySender,
		&s.replyDeletedAt,
		&s.replyPreview,
		&s.replyAttachments,
		&s.replyRoll,
		&s.replyEvent,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get message: %w", err)
	}

	attByMsg, err := r.batchAttachments(ctx, []string{s.id})
	if err != nil {
		return nil, err
	}


	payload := &dtos.MessagePayload{
		ID:               s.id,
		SenderID:         s.senderID,
		Body:             s.body,
		Attachments:      attByMsg[s.id],
			Roll:             s.roll,
			Event:            s.event,
		CreatedAt:        s.createdAt,
		EditedAt:         s.editedAt,
		ClientNonce:      s.clientNonce,
	}

	if s.replyID != nil {
		payload.ReplyTo = &dtos.ReplySnippet{
			MessageID: *s.replyID,
			SenderID:  *s.replySender,
			Attachments: s.replyAttachments,
			Roll:      s.replyRoll,
				Event:     s.replyEvent,
			Deleted:   s.replyDeletedAt != nil,
		}

		if s.replyPreview != nil {
			payload.ReplyTo.ContentPreview = *s.replyPreview
		}
	}

	return payload, nil
}


func (r *chatRepository) batchAttachments(ctx context.Context, messageIDs []string) (map[string][]dtos.Attachment, error) {
	query, args, err := r.psql.
		Select("message_id", "id", "name", "mime_type", "size_bytes", "width", "height", "duration_ms").
		From("message_attachments").
		Where(sq.Eq{"message_id": messageIDs}).
		OrderBy("position").
		ToSql()
	if err != nil {
		return nil, fmt.Errorf("build attachments query: %w", err)
	}

	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query attachments: %w", err)
	}
	defer rows.Close()

	out := make(map[string][]dtos.Attachment)
	for rows.Next() {
		var msgID string
		var a dtos.Attachment
		if err := rows.Scan(&msgID, &a.ID, &a.FileName, &a.MIMEType, &a.SizeBytes, &a.Width, &a.Height, &a.DurationMs); err != nil {
			return nil, fmt.Errorf("scan attachment row: %w", err)
		}
		out[msgID] = append(out[msgID], a)
	}
	return out, rows.Err()
}

func (r *chatRepository) AddMembers(ctx context.Context, chatID string, userIDs []string) error {
	ins := r.psql.
		Insert("chat_members").
		Columns("chat_id", "user_id", "role")
	for _, uid := range userIDs {
		ins = ins.Values(chatID, uid, dtos.ChatMemberRole)
	}
	insSQL, insArgs, err := ins.
		Suffix("ON CONFLICT (chat_id, user_id) DO NOTHING").
		ToSql()
	if err != nil {
		return fmt.Errorf("build members upsert: %w", err)
	}

	if _, err := execFromCtx(ctx, r.db).Exec(ctx, insSQL, insArgs...); err != nil {
		return fmt.Errorf("exec get general id: %w", err)
	}
	return nil
}

func (r *chatRepository) GetPermissions(ctx context.Context, chatID, userID string) (*dtos.ChatPermissions, error) {
	// Owner rows never exist in chat_role_permissions by design (the
	// schema seeds admin+member only) — cm.role = 'owner' short-circuits
	// every column to true before COALESCE is even consulted. For
	// admin/member, COALESCE falls back to the same defaults the
	// columns themselves declare, so "no row yet" behaves identically
	// to "a row with default values" — consistent with the fix already
	// applied to GetSendPermission.
	query, args, err := r.psql.
		Select(
			"cm.role",
			writableChat+" AND (cm.role = 'owner' OR COALESCE(crp.can_send_messages, TRUE))",
			writableChat+" AND (cm.role = 'owner' OR COALESCE(crp.can_send_files, TRUE))",
			writableChat+" AND (cm.role = 'owner' OR COALESCE(crp.can_pin_messages, TRUE))",
			"cm.role = 'owner' OR COALESCE(crp.can_change_info, FALSE)",
			"cm.role = 'owner' OR COALESCE(crp.can_add_members, FALSE)",
			"cm.role = 'owner' OR COALESCE(crp.can_remove_members, FALSE)",
			"cm.role = 'owner' OR COALESCE(crp.can_delete_messages, FALSE)",
			"cm.role = 'owner' OR COALESCE(crp.can_manage_roles, FALSE)",
			"cm.role = 'owner' OR COALESCE(crp.can_manage_permissions, FALSE)",
		).
		From("chat_members cm").
		Join("chats c ON c.id = cm.chat_id").
		LeftJoin("chat_role_permissions crp ON crp.chat_id = cm.chat_id AND crp.role = cm.role").
		Where(sq.Eq{"cm.chat_id": chatID, "cm.user_id": userID}).
		ToSql()
	if err != nil {
		return nil, fmt.Errorf("build permissions query: %w", err)
	}

	var p dtos.ChatPermissions
	if err := r.db.QueryRow(ctx, query, args...).Scan(
		&p.Role, &p.CanSendMessages, &p.CanSendFiles, &p.CanPinMessages,
		&p.CanChangeInfo, &p.CanAddMembers, &p.CanRemoveMembers,
		&p.CanDeleteMessages, &p.CanManageRoles, &p.CanManagePermissions,
	); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("query permissions: %w", err)
	}
	return &p, nil
}

// GetMessageOwner returns a message's sender, empty for an event, and
// whether it is a dice roll. Soft-deleted messages are
// treated as not found — they never leave the backend, but callers acting
// on a message (edit, delete, pin) should see the same "gone" result as
// if the row didn't exist.
func (r *chatRepository) GetMessageOwner(ctx context.Context, chatID, messageID string) (string, bool, error) {
	query, args, err := r.psql.
		Select("COALESCE(sender_id::text, '')", "roll IS NOT NULL").
		From("messages").
		Where(sq.Eq{"id": messageID, "chat_id": chatID}).
		Where("deleted_at IS NULL").
		ToSql()
	if err != nil {
		return "", false, fmt.Errorf("build get message owner query: %w", err)
	}

	var senderID string
	var isRoll bool
	if err := r.db.QueryRow(ctx, query, args...).Scan(&senderID, &isRoll); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", false, ErrNotFound
		}
		return "", false, fmt.Errorf("query message owner: %w", err)
	}
	return senderID, isRoll, nil
}

func (r *chatRepository) EditMessage(ctx context.Context, in *EditMessageParams) (*dtos.MessagePayload, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx) // no-op once committed

	updateMsg, args, err := r.psql.
		Update("messages").
		Set("body", in.Body).
		Set("edited_at", sq.Expr("NOW()")).
		Where(sq.Eq{"id": in.MessageID, "chat_id": in.ChatID}).
		Where("deleted_at IS NULL").
		Suffix("RETURNING sender_id, created_at, edited_at, reply_to_id").
		ToSql()
	if err != nil {
		return nil, fmt.Errorf("build update message query: %w", err)
	}

	var (
		senderID  string
		createdAt time.Time
		editedAt  *time.Time
		replyToID *string
	)
	if err := tx.QueryRow(ctx, updateMsg, args...).Scan(&senderID, &createdAt, &editedAt, &replyToID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("update message: %w", err)
	}

	delMentions, args, err := r.psql.
		Delete("message_mentions").
		Where(sq.Eq{"message_id": in.MessageID}).
		ToSql()
	if err != nil {
		return nil, fmt.Errorf("build delete mentions query: %w", err)
	}
	if _, err := tx.Exec(ctx, delMentions, args...); err != nil {
		return nil, fmt.Errorf("delete mentions: %w", err)
	}

	if len(in.MentionedUserIDs) > 0 {
		mentionBuilder := r.psql.Insert("message_mentions").Columns("message_id", "mentioned_user_id")
		for _, uid := range in.MentionedUserIDs {
			mentionBuilder = mentionBuilder.Values(in.MessageID, uid)
		}
		q, args, err := mentionBuilder.ToSql()
		if err != nil {
			return nil, fmt.Errorf("build insert mentions query: %w", err)
		}
		if _, err := tx.Exec(ctx, q, args...); err != nil {
			return nil, fmt.Errorf("insert mentions: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit tx: %w", err)
	}

	attByMsg, err := r.batchAttachments(ctx, []string{in.MessageID})
	if err != nil {
		return nil, err
	}

	var replyTo *dtos.ReplySnippet
	if replyToID != nil {
		replyTo, err = r.GetReplySnippet(ctx, in.ChatID, *replyToID)
		if err != nil {
			return nil, fmt.Errorf("get reply snippet: %w", err)
		}
	}

	return &dtos.MessagePayload{
		ID:               in.MessageID,
		SenderID:         senderID,
		Body:             in.Body,
		ReplyTo:          replyTo,
		Attachments:      attByMsg[in.MessageID],
		CreatedAt:        createdAt,
		EditedAt:         editedAt,
	}, nil
}

func (r *chatRepository) ListPinned(ctx context.Context, chatID string) ([]dtos.PinPayload, error) {
	query, args, err := r.psql.
		Select(
			"message_id",
			"pinned_by", "pinned_at", "order_index",
		).
		From("pinned_messages").
		Where(sq.Eq{"chat_id": chatID}).
		OrderBy("order_index NULLS LAST", "pinned_at DESC").
		ToSql()
	if err != nil {
		return nil, fmt.Errorf("build list pinned query: %w", err)
	}

	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query pinned messages: %w", err)
	}
	defer rows.Close()

	type scanned struct {
		id   		string
		pinnedBy    string
		pinnedAt    time.Time
		orderIndex  *int16
	}

	var scannedRows []scanned
	for rows.Next() {
		var s scanned
		if err := rows.Scan(&s.id,
			&s.pinnedBy, &s.pinnedAt, &s.orderIndex); err != nil {
			return nil, fmt.Errorf("scan pinned message row: %w", err)
		}
		scannedRows = append(scannedRows, s)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate pinned message rows: %w", err)
	}
	if len(scannedRows) == 0 {
		return []dtos.PinPayload{}, nil
	}

	out := make([]dtos.PinPayload, len(scannedRows))
	for i, s := range scannedRows {
		out[i] = dtos.PinPayload{
			MessageID: s.id,
			PinnedBy: s.pinnedBy,
			PinnedAt: s.pinnedAt,
			OrderIndex: s.orderIndex,
		}
	}
	return out, nil
}

func (r *chatRepository) SetPinned(ctx context.Context, chatID, messageID string, pinned bool, actorID string) (*dtos.PinPayload, error) {
	db := execFromCtx(ctx, r.db)

	if !pinned {
		query, args, err := r.psql.
			Delete("pinned_messages").
			Where(sq.Eq{"message_id": messageID, "chat_id": chatID}).
			ToSql()
		if err != nil {
			return nil, fmt.Errorf("build unpin query: %w", err)
		}
		tag, err := db.Exec(ctx, query, args...)
		if err != nil {
			return nil, fmt.Errorf("unpin message: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return nil, ErrNotFound
		}
		return &dtos.PinPayload{MessageID: messageID}, nil
	}

	// INSERT ... SELECT guards existence and non-deletion in one round
	// trip instead of a separate SELECT first: if the message doesn't
	// exist, isn't in this chat, or is soft-deleted, EXISTS is false,
	// the SELECT yields no row, nothing is inserted, and the RETURNING
	// scan below comes back empty — same ErrNotFound path used by
	// EditMessage/DeleteMessage.
	src := r.psql.
		Select().
		Column("? AS chat_id", chatID).
		Column("? AS message_id", messageID).
		Column("? AS pinned_by", actorID).
		Where("EXISTS (SELECT 1 FROM messages WHERE id = ? AND chat_id = ? AND deleted_at IS NULL)",
			messageID, chatID)

	query, args, err := r.psql.
		Insert("pinned_messages").
		Columns("chat_id", "message_id", "pinned_by").
		Select(src).
		Suffix(`
			ON CONFLICT (message_id) DO UPDATE
				SET pinned_by = EXCLUDED.pinned_by, pinned_at = NOW()
			RETURNING pinned_by, pinned_at
		`).
		ToSql()
	if err != nil {
		return nil, fmt.Errorf("build pin message query: %w", err)
	}

	var pinnedBy string
	var pinnedAt time.Time
	if err := db.QueryRow(ctx, query, args...).Scan(&pinnedBy, &pinnedAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("pin message: %w", err)
	}

	return &dtos.PinPayload{MessageID: messageID, PinnedBy: pinnedBy, PinnedAt: pinnedAt}, nil
}

// DeleteMessage returns the ids of the message's files, which are left for the
// caller to delete from the storage.
func (r *chatRepository) DeleteMessage(ctx context.Context, chatID, messageID string) ([]string, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx) // no-op once committed

	query, args, err := r.psql.
		Update("messages").
		Set("deleted_at", sq.Expr("NOW()")).
		Where(sq.Eq{"id": messageID, "chat_id": chatID}).
		Where("deleted_at IS NULL").
		ToSql()
	if err != nil {
		return nil, fmt.Errorf("build delete message query: %w", err)
	}

	tag, err := tx.Exec(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("delete message: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrNotFound
	}

	// Soft delete doesn't trigger pinned_messages' ON DELETE CASCADE (that
	// only fires on a hard DELETE FROM messages), so a deleted message
	// left pinned would silently linger. Unpin explicitly.
	unpinQuery, unpinArgs, err := r.psql.
		Delete("pinned_messages").
		Where(sq.Eq{"message_id": messageID}).
		ToSql()
	if err != nil {
		return nil, fmt.Errorf("build unpin-on-delete query: %w", err)
	}
	if _, err := tx.Exec(ctx, unpinQuery, unpinArgs...); err != nil {
		return nil, fmt.Errorf("unpin on delete: %w", err)
	}

	rows, err := tx.Query(ctx, "DELETE FROM message_attachments WHERE message_id = $1 RETURNING id::text", messageID)
	if err != nil {
		return nil, fmt.Errorf("delete attachments: %w", err)
	}
	fileIDs, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("delete attachments: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit tx: %w", err)
	}
	return fileIDs, nil
}