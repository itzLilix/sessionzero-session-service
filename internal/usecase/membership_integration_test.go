package usecase

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	sq "github.com/Masterminds/squirrel"
	"github.com/google/uuid"
	"github.com/itzLilix/sessionzero-session-service/internal/entities"
	"github.com/itzLilix/sessionzero-session-service/internal/infrastructure"
	"github.com/itzLilix/sessionzero-shared/dtos"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// Walks one session through joining, tying, untying and deletion against a real
// database, checking after each step who can write where. Membership rules live
// in SQL, so mocks can't cover them. Point TEST_DATABASE_URL at a throwaway copy
// of the session database with all migrations applied.
func TestMembershipFollowsSessionsAndCampaigns(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	db, err := pgxpool.New(ctx, url)
	require.NoError(t, err)
	t.Cleanup(db.Close)

	master := &entities.Viewer{UserID: uuid.NewString()}
	anna := &entities.Viewer{UserID: uuid.NewString()}
	boris := &entities.Viewer{UserID: uuid.NewString()}
	vera := &entities.Viewer{UserID: uuid.NewString()}
	t.Cleanup(func() {
		for _, table := range []string{"campaigns", "sessions"} {
			_, err := db.Exec(ctx, "DELETE FROM "+table+" WHERE master_id = $1", master.UserID)
			assert.NoError(t, err)
		}
	})

	profile, broker := NewMockProfileClient(t), NewMockProfileBroker(t)
	profile.EXPECT().GetBriefs(mock.Anything, []string{vera.UserID}).
		Return(map[string]dtos.UserBrief{vera.UserID: {ID: vera.UserID}}, nil)
	profile.EXPECT().GetBriefs(mock.Anything, mock.Anything).Return(nil, nil) // names on the chat page
	broker.EXPECT().UpdateStats(mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()

	psql := sq.StatementBuilder.PlaceholderFormat(sq.Dollar)
	sessionRepo := infrastructure.NewSessionRepository(db, psql)
	campaignRepo := infrastructure.NewCampaignRepository(db, psql)
	chatRepo := infrastructure.NewChatRepository(db, psql)
	tx := infrastructure.NewTxManager(db)
	events := NewChatEvents(chatRepo, profile, &fakeAnnouncer{})
	sessions := NewSessionUsecase(sessionRepo, campaignRepo, chatRepo, profile, broker, tx, events)
	campaigns := NewCampaignUsecase(campaignRepo, sessionRepo, chatRepo, tx, events)
	chats := NewChatUsecase(chatRepo, sessionRepo, profile, NewMockImageUploader(t), NewMockFileStorage(t), tx)

	var systemID string
	require.NoError(t, db.QueryRow(ctx, "SELECT id FROM game_systems LIMIT 1").Scan(&systemID))

	title, format, seats, date := "Membership test", dtos.Online, int16(4), time.Now().Add(time.Hour)
	newSession := func(campaignID string) string {
		s, err := sessions.Create(ctx, CreateSessionInput{
			SessionInput: SessionInput{Title: &title, Format: &format, SystemID: &systemID, MaxSeats: &seats, ScheduledAt: &date},
			CampaignID:   campaignID,
			Publish:      true,
		}, master)
		require.NoError(t, err)
		return s.Id
	}

	// writesIn asserts each viewer sees exactly one general chat on the session
	// page, in the expected scope, and may send to it. It returns the chat id.
	writesIn := func(sessionID string, campaign bool, viewers ...*entities.Viewer) string {
		t.Helper()
		var chatID string
		for _, v := range viewers {
			page, err := chats.ListForSession(ctx, sessionID, v)
			require.NoError(t, err)
			list := page.Chats
			require.Len(t, list, 1)
			assert.Equal(t, campaign, list[0].CampaignID != nil, "chat scope")
			canSend, err := chatRepo.GetSendPermission(ctx, list[0].ID, v.UserID)
			require.NoError(t, err, "not a member of the chat")
			assert.True(t, canSend)
			chatID = list[0].ID
		}
		return chatID
	}
	hasNoAccess := func(chatID string, v *entities.Viewer) {
		t.Helper()
		ok, err := chats.CanAccessChat(ctx, chatID, v)
		require.NoError(t, err)
		assert.False(t, ok, "still has access")
		_, err = chatRepo.GetSendPermission(ctx, chatID, v.UserID)
		assert.True(t, errors.Is(err, infrastructure.ErrNotFound), "still a member")
	}

	campaign, err := campaigns.Create(ctx, CampaignInput{Title: &title}, master)
	require.NoError(t, err)
	first := newSession("")

	// writable is what every change to a chat is gated on.
	writable := func(chatID string, v *entities.Viewer) bool {
		t.Helper()
		ok, err := chatRepo.CanWrite(ctx, chatID, v.UserID)
		require.NoError(t, err)
		return ok
	}

	require.NoError(t, sessions.Join(ctx, first, anna))
	ownChat := writesIn(first, false, master, anna)
	assert.True(t, writable(ownChat, anna))

	require.NoError(t, campaigns.TieSession(ctx, campaign.ID, TieSessionInput{SessionID: first}, master))
	writesIn(first, true, master, anna)
	assert.False(t, writable(ownChat, anna), "archived chat is read-only")
	_, err = chats.SendMessage(ctx, SendMessageInput{ChatID: ownChat, Body: "late"}, anna)
	assert.ErrorIs(t, err, ErrForbidden)
	history, err := chats.CanAccessChat(ctx, ownChat, anna)
	require.NoError(t, err)
	assert.True(t, history, "archived chat stays readable")

	require.NoError(t, sessions.Join(ctx, first, boris))
	campaignChat := writesIn(first, true, master, anna, boris)

	second := newSession(campaign.ID)
	require.NoError(t, sessions.Join(ctx, second, anna))

	require.NoError(t, campaigns.UntieSession(ctx, campaign.ID, first, master))
	writesIn(first, false, master, anna, boris)
	writesIn(second, true, master, anna) // anna still plays here
	hasNoAccess(campaignChat, boris)

	err = campaigns.UntieSession(ctx, campaign.ID, first, master)
	assert.ErrorIs(t, err, ErrNotFound)
	assert.NotErrorIs(t, err, ErrInternal)
	writesIn(first, false, master, anna, boris)

	require.NoError(t, campaigns.TieSession(ctx, campaign.ID, TieSessionInput{SessionID: first}, master))
	writesIn(first, true, master, anna, boris)

	// Deleting a session counts as leaving it.
	require.NoError(t, sessions.Delete(ctx, first, master))
	writesIn(second, true, master, anna)
	hasNoAccess(campaignChat, boris)

	require.NoError(t, sessions.AddPlayers(ctx, second, []string{vera.UserID}, master))
	writesIn(second, true, master, anna, vera)

	require.NoError(t, campaigns.Delete(ctx, campaign.ID, master))
	writesIn(second, false, master, anna, vera)

	third := newSession("")
	require.NoError(t, sessions.Join(ctx, third, boris))
	writesIn(third, false, master, boris)
}
