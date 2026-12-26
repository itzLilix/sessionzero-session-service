package infrastructure

import (
	"context"
	"errors"
	"fmt"

	"github.com/itzLilix/sessionzero-shared/dtos"
	"github.com/jackc/pgx/v5"
)

// A chat belongs to a room: a standalone session or a campaign. The chats of a
// tied session may be carried into its campaign, which is a row in
// campaign_chat_attachments: they still belong to the session and go back with
// it. Chats that are not carried are archived for as long as the tie lasts.

type CreateGroupChatParams struct {
	SessionID  string
	OwnerID    string
	MemberIDs  []string // without the owner
	Title      string
	PictureURL *string
}

// LockSession keeps the session from being tied, untied or deleted until the
// transaction ends, so the room of its chats can't change meanwhile.
func (r *chatRepository) LockSession(ctx context.Context, sessionID string) error {
	return r.lockSession(ctx, sessionID, "FOR SHARE")
}

func (r *chatRepository) lockSession(ctx context.Context, sessionID, mode string) error {
	var one int
	err := execFromCtx(ctx, r.db).QueryRow(ctx, "SELECT 1 FROM sessions WHERE id = $1 "+mode, sessionID).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("lock session: %w", err)
	}
	return nil
}

// ListRoomUsers returns everyone who can be in a chat opened from the session:
// the master and the active players of the session or, if it is tied, of the
// whole campaign.
func (r *chatRepository) ListRoomUsers(ctx context.Context, sessionID string) ([]string, error) {
	return r.queryIDs(ctx, "list room users", `
		SELECT master_id FROM sessions WHERE id = $1
		UNION
		SELECT player_id FROM session_players WHERE session_id = $1 AND status = 'active'
		UNION
		SELECT sp.player_id
		FROM campaign_sessions own
		JOIN campaign_sessions cs ON cs.campaign_id = own.campaign_id
		JOIN session_players sp ON sp.session_id = cs.session_id AND sp.status = 'active'
		WHERE own.session_id = $1
	`, sessionID)
}

// ListMemberIDs returns the members of the chat.
func (r *chatRepository) ListMemberIDs(ctx context.Context, chatID string) ([]string, error) {
	return r.queryIDs(ctx, "list member ids", "SELECT user_id FROM chat_members WHERE chat_id = $1", chatID)
}

// ListChatUsers returns everyone whose name the chats may show: members, both
// sides of a direct chat and the authors of messages, some of whom have left.
func (r *chatRepository) ListChatUsers(ctx context.Context, chatIDs []string) ([]string, error) {
	return r.queryIDs(ctx, "list chat users", `
		SELECT user_id FROM chat_members WHERE chat_id = ANY($1)
		UNION
		SELECT dm_user_low FROM chats WHERE id = ANY($1) AND kind = 'direct'
		UNION
		SELECT dm_user_high FROM chats WHERE id = ANY($1) AND kind = 'direct'
		UNION
		SELECT sender_id FROM messages WHERE chat_id = ANY($1) AND deleted_at IS NULL AND sender_id IS NOT NULL
	`, chatIDs)
}

// GroupDeparture tells who has been removed from a group.
type GroupDeparture struct {
	ChatID  string
	UserIDs []string
}

// removeMembers runs a query deleting from chat_members cm and passes on the
// groups left without an owner.
func (r *chatRepository) removeMembers(ctx context.Context, op, query string, args ...any) ([]GroupDeparture, error) {
	rows, err := execFromCtx(ctx, r.db).Query(ctx, `
		WITH gone AS (`+query+` RETURNING cm.chat_id, cm.user_id)
		SELECT gone.chat_id::text, array_agg(gone.user_id::text ORDER BY gone.user_id)
		FROM gone
		JOIN chats c ON c.id = gone.chat_id AND c.kind = 'group'
		GROUP BY gone.chat_id
	`, args...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	left, err := pgx.CollectRows(rows, pgx.RowToStructByPos[GroupDeparture])
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	groups := make([]string, len(left))
	for i, d := range left {
		groups[i] = d.ChatID
	}
	return left, r.ensureGroupOwners(ctx, groups)
}

func (r *chatRepository) queryIDs(ctx context.Context, op, query string, args ...any) ([]string, error) {
	rows, err := execFromCtx(ctx, r.db).Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	return ids, nil
}

// CreateGroupChat must run in a transaction holding LockSession.
func (r *chatRepository) CreateGroupChat(ctx context.Context, p *CreateGroupChatParams) (string, error) {
	db := execFromCtx(ctx, r.db)

	var chatID string
	err := db.QueryRow(ctx, `
		INSERT INTO chats (campaign_id, session_id, kind, title, picture_url, created_by)
		SELECT cs.campaign_id, CASE WHEN cs.campaign_id IS NULL THEN s.id END, 'group', $2, $3, $4
		FROM sessions s
		LEFT JOIN campaign_sessions cs ON cs.session_id = s.id
		WHERE s.id = $1
		RETURNING id
	`, p.SessionID, p.Title, p.PictureURL, p.OwnerID).Scan(&chatID)
	if err != nil {
		return "", fmt.Errorf("insert group chat: %w", err)
	}

	if _, err := db.Exec(ctx,
		"INSERT INTO chat_members (chat_id, user_id, role) VALUES ($1, $2, 'owner')", chatID, p.OwnerID); err != nil {
		return "", fmt.Errorf("insert group owner: %w", err)
	}
	if err := r.AddMembers(ctx, chatID, p.MemberIDs); err != nil {
		return "", err
	}
	if err := r.InitChatPermissions(ctx, chatID); err != nil {
		return "", err
	}
	return chatID, nil
}

// OpenDirectChat returns the pair's chat in the session's room, creating it if
// there is none yet. Must run in a transaction holding LockSession.
func (r *chatRepository) OpenDirectChat(ctx context.Context, sessionID, userID, otherID string) (string, error) {
	db := execFromCtx(ctx, r.db)

	find := func() (string, error) {
		var id string
		err := db.QueryRow(ctx, `
			SELECT c.id
			FROM chats c
			LEFT JOIN campaign_sessions cs ON cs.session_id = $1
			WHERE c.kind = 'direct'
			  AND c.dm_user_low = LEAST($2::uuid, $3::uuid)
			  AND c.dm_user_high = GREATEST($2::uuid, $3::uuid)
			  AND (
				c.campaign_id = cs.campaign_id
				OR (cs.campaign_id IS NULL AND c.session_id = $1)
				OR EXISTS (
					SELECT 1 FROM campaign_chat_attachments cca
					WHERE cca.campaign_id = cs.campaign_id AND cca.chat_id = c.id
				)
			  )
			LIMIT 1
		`, sessionID, userID, otherID).Scan(&id)
		return id, err
	}

	chatID, err := find()
	if errors.Is(err, pgx.ErrNoRows) {
		if _, err := db.Exec(ctx, `
			INSERT INTO chats (campaign_id, session_id, kind, created_by, dm_user_low, dm_user_high)
			SELECT cs.campaign_id, CASE WHEN cs.campaign_id IS NULL THEN s.id END, 'direct',
			       $2::uuid, LEAST($2::uuid, $3::uuid), GREATEST($2::uuid, $3::uuid)
			FROM sessions s
			LEFT JOIN campaign_sessions cs ON cs.session_id = s.id
			WHERE s.id = $1
			ON CONFLICT DO NOTHING
		`, sessionID, userID, otherID); err != nil {
			return "", fmt.Errorf("insert direct chat: %w", err)
		}
		// Also finds the chat the other side opened at the same moment.
		chatID, err = find()
	}
	if err != nil {
		return "", fmt.Errorf("find direct chat: %w", err)
	}

	// An unused chat is listed only for the one who opened it (see
	// ListSessionChats); without created_by it is listed for both.
	if _, err := db.Exec(ctx, `
		UPDATE chats SET created_by = NULL
		WHERE id = $1 AND last_message_at IS NULL AND created_by <> $2
	`, chatID, userID); err != nil {
		return "", fmt.Errorf("reveal direct chat: %w", err)
	}
	if err := r.AddMembers(ctx, chatID, []string{userID, otherID}); err != nil {
		return "", err
	}
	if err := r.InitChatPermissions(ctx, chatID); err != nil {
		return "", err
	}
	return chatID, nil
}

// MoveSessionChats puts away the chats of a session that has just been tied. The
// general chat is always archived in favour of the campaign's. The others are
// carried into the campaign or, if carry is false, archived as well. A direct
// chat is also archived if its pair already has one in the campaign.
func (r *chatRepository) MoveSessionChats(ctx context.Context, sessionID, campaignID string, carry bool) error {
	db := execFromCtx(ctx, r.db)

	// Waits for chats that are being created in the session right now.
	if err := r.lockSession(ctx, sessionID, "FOR UPDATE"); err != nil {
		return err
	}
	if carry {
		if _, err := db.Exec(ctx, `
			INSERT INTO campaign_chat_attachments (campaign_id, chat_id)
			SELECT $2, c.id
			FROM chats c
			WHERE c.session_id = $1 AND c.kind <> 'general' AND c.archived_at IS NULL
			  AND NOT (c.kind = 'direct' AND EXISTS (
				SELECT 1
				FROM chats o
				WHERE o.kind = 'direct' AND o.id <> c.id
				  AND o.dm_user_low = c.dm_user_low AND o.dm_user_high = c.dm_user_high
				  AND (o.campaign_id = $2 OR EXISTS (
					SELECT 1 FROM campaign_chat_attachments cca
					WHERE cca.campaign_id = $2 AND cca.chat_id = o.id
				  ))
			  ))
			ON CONFLICT DO NOTHING
		`, sessionID, campaignID); err != nil {
			return fmt.Errorf("carry session chats: %w", err)
		}
	}
	if _, err := db.Exec(ctx, `
		UPDATE chats c SET archived_at = NOW()
		WHERE c.session_id = $1 AND c.archived_at IS NULL
		  AND NOT EXISTS (
			SELECT 1 FROM campaign_chat_attachments cca
			WHERE cca.campaign_id = $2 AND cca.chat_id = c.id
		  )
	`, sessionID, campaignID); err != nil {
		return fmt.Errorf("archive session chats: %w", err)
	}
	return nil
}

// RestoreSessionChats undoes MoveSessionChats for a session that is no longer
// tied. Members who don't take part in the session itself stay behind: those of
// groups are returned.
func (r *chatRepository) RestoreSessionChats(ctx context.Context, sessionID string) ([]GroupDeparture, error) {
	db := execFromCtx(ctx, r.db)

	if _, err := db.Exec(ctx, `
		DELETE FROM campaign_chat_attachments cca
		USING chats c
		WHERE c.id = cca.chat_id AND c.session_id = $1
	`, sessionID); err != nil {
		return nil, fmt.Errorf("detach session chats: %w", err)
	}
	if _, err := db.Exec(ctx, "UPDATE chats SET archived_at = NULL WHERE session_id = $1", sessionID); err != nil {
		return nil, fmt.Errorf("unarchive session chats: %w", err)
	}

	return r.removeMembers(ctx, "remove outsiders from session chats", `
		DELETE FROM chat_members cm
		USING chats c, sessions s
		WHERE s.id = $1 AND c.session_id = s.id AND cm.chat_id = c.id
		  AND c.kind <> 'general' AND cm.user_id <> s.master_id
		  AND NOT EXISTS (
			SELECT 1 FROM session_players sp
			WHERE sp.session_id = s.id AND sp.player_id = cm.user_id AND sp.status = 'active'
		  )
	`, sessionID)
}

// KeepCarriedChats gives the campaign the chats the session brought into it, so
// they outlive the session. Call it in a transaction, before deleting a session.
func (r *chatRepository) KeepCarriedChats(ctx context.Context, sessionID string) error {
	db := execFromCtx(ctx, r.db)

	if err := r.lockSession(ctx, sessionID, "FOR UPDATE"); err != nil {
		return err
	}
	if _, err := db.Exec(ctx, `
		WITH carried AS (
			DELETE FROM campaign_chat_attachments cca
			USING chats c
			WHERE c.id = cca.chat_id AND c.session_id = $1
			RETURNING cca.chat_id, cca.campaign_id
		)
		UPDATE chats c SET session_id = NULL, campaign_id = carried.campaign_id
		FROM carried
		WHERE c.id = carried.chat_id
	`, sessionID); err != nil {
		return fmt.Errorf("keep carried chats: %w", err)
	}
	return nil
}

// SyncChatMembers adds every active player of the session to the chats they
// belong in: the general chat currently in effect for the session (the
// campaign's while tied, its own otherwise) and their earlier direct chats in
// the same room. It only adds, existing rows keep their role. Call it after
// anything that changes the session's players or its room.
func (r *chatRepository) SyncChatMembers(ctx context.Context, sessionID string) error {
	_, err := execFromCtx(ctx, r.db).Exec(ctx, `
		INSERT INTO chat_members (chat_id, user_id, role)
		SELECT c.id, sp.player_id, 'member'
		FROM session_players sp
		LEFT JOIN campaign_sessions cs ON cs.session_id = sp.session_id
		JOIN chats c ON (
			c.campaign_id = cs.campaign_id
			OR (cs.campaign_id IS NULL AND c.session_id = sp.session_id AND c.archived_at IS NULL)
			OR EXISTS (
				SELECT 1 FROM campaign_chat_attachments cca
				WHERE cca.campaign_id = cs.campaign_id AND cca.chat_id = c.id
			)
		)
		WHERE sp.session_id = $1 AND sp.status = 'active'
		  AND (
			c.kind = 'general'
			OR (c.kind = 'direct' AND sp.player_id IN (c.dm_user_low, c.dm_user_high))
		  )
		ON CONFLICT (chat_id, user_id) DO NOTHING
	`, sessionID)
	if err != nil {
		return fmt.Errorf("sync chat members: %w", err)
	}
	return nil
}

// RemoveFromCampaignChats drops the session's players from the chats of its
// campaign, keeping those active in another session of that campaign. The chats
// the session itself brought are left alone. A session outside any campaign is a
// no-op. Must run in a transaction, before the session is untied or deleted.
func (r *chatRepository) RemoveFromCampaignChats(ctx context.Context, sessionID string) ([]GroupDeparture, error) {
	return r.removeFromChats(ctx, sessionID, nil)
}

// RemovePlayerFromChats drops one player from every chat of the session's room,
// unless they are active in another session of its campaign. Call it in a
// transaction when a player leaves the session or is kicked. The groups they
// were in are returned.
func (r *chatRepository) RemovePlayerFromChats(ctx context.Context, sessionID, playerID string) ([]GroupDeparture, error) {
	return r.removeFromChats(ctx, sessionID, &playerID)
}

func (r *chatRepository) removeFromChats(ctx context.Context, sessionID string, playerID *string) ([]GroupDeparture, error) {
	// Join locks this row too, so nobody can take a seat until we commit.
	if err := r.lockSession(ctx, sessionID, "FOR UPDATE"); err != nil {
		return nil, err
	}

	// Anyone promoted in a general chat stays there; groups and direct chats are
	// for participants only.
	return r.removeMembers(ctx, "remove from chats", `
		DELETE FROM chat_members cm
		USING session_players sp
		LEFT JOIN campaign_sessions cs ON cs.session_id = sp.session_id, chats c
		WHERE sp.session_id = $1
		  AND ($2::uuid IS NULL OR sp.player_id = $2)
		  AND cm.chat_id = c.id AND cm.user_id = sp.player_id
		  AND (c.kind <> 'general' OR cm.role = 'member')
		  AND (
			c.campaign_id = cs.campaign_id
			OR (c.session_id = $1 AND $2::uuid IS NOT NULL)
			OR (c.session_id <> $1 AND EXISTS (
				SELECT 1 FROM campaign_chat_attachments cca
				WHERE cca.campaign_id = cs.campaign_id AND cca.chat_id = c.id
			))
		  )
		  AND NOT EXISTS (
			SELECT 1
			FROM campaign_sessions other
			JOIN session_players osp ON osp.session_id = other.session_id
			WHERE other.campaign_id = cs.campaign_id
			  AND other.session_id <> $1
			  AND osp.player_id = sp.player_id
			  AND osp.status = 'active'
		  )
	`, sessionID, playerID)
}

// ensureGroupOwners passes a group whose owner is gone to its highest-ranking,
// longest-standing member.
func (r *chatRepository) ensureGroupOwners(ctx context.Context, chatIDs []string) error {
	if len(chatIDs) == 0 {
		return nil
	}
	_, err := execFromCtx(ctx, r.db).Exec(ctx, `
		UPDATE chat_members cm SET role = 'owner'
		FROM (
			SELECT DISTINCT ON (m.chat_id) m.chat_id, m.user_id
			FROM chat_members m
			JOIN chats c ON c.id = m.chat_id AND c.kind = 'group'
			WHERE m.chat_id = ANY($1)
			ORDER BY m.chat_id, m.role DESC, m.joined_at, m.user_id
		) heir
		WHERE cm.chat_id = heir.chat_id AND cm.user_id = heir.user_id AND cm.role <> 'owner'
	`, chatIDs)
	if err != nil {
		return fmt.Errorf("hand over groups: %w", err)
	}
	return nil
}

// GetSessionChat returns one chat as ListSessionChats shows it to the user.
func (r *chatRepository) GetSessionChat(ctx context.Context, sessionID, chatID, userID string) (*dtos.ChatSummary, error) {
	chats, err := r.ListSessionChats(ctx, sessionID, userID)
	if err != nil {
		return nil, err
	}
	for i := range chats {
		if chats[i].ID == chatID {
			return &chats[i], nil
		}
	}
	return nil, ErrNotFound
}
