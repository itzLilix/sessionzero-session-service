package usecase

import (
	"context"
	"os"
	"slices"
	"sync"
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

type roomFixture struct {
	t         *testing.T
	db        *pgxpool.Pool
	repo      ChatRepository
	tx        infrastructure.TxManager
	sessions  *sessionUsecase
	campaigns *campaignUsecase
	chats     *chatUsecase
	announced *fakeAnnouncer
	files     FileStorage
	systemID  string

	master, anna, boris, vera *entities.Viewer
}

// newRoomFixture needs TEST_DATABASE_URL, see membership_integration_test.go.
func newRoomFixture(t *testing.T) *roomFixture {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	db, err := pgxpool.New(ctx, url)
	require.NoError(t, err)
	t.Cleanup(db.Close)

	viewer := func() *entities.Viewer { return &entities.Viewer{UserID: uuid.NewString()} }
	f := &roomFixture{t: t, db: db, master: viewer(), anna: viewer(), boris: viewer(), vera: viewer()}
	t.Cleanup(func() {
		for _, table := range []string{"campaigns", "sessions"} {
			_, err := db.Exec(ctx, "DELETE FROM "+table+" WHERE master_id = $1", f.master.UserID)
			assert.NoError(t, err)
		}
	})

	profile, broker := NewMockProfileClient(t), NewMockProfileBroker(t)
	profile.EXPECT().GetBriefs(mock.Anything, mock.Anything).Return(nil, nil).Maybe()
	broker.EXPECT().UpdateStats(mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()

	psql := sq.StatementBuilder.PlaceholderFormat(sq.Dollar)
	sessionRepo := infrastructure.NewSessionRepository(db, psql)
	campaignRepo := infrastructure.NewCampaignRepository(db, psql)
	f.repo = infrastructure.NewChatRepository(db, psql)
	f.tx = infrastructure.NewTxManager(db)
	f.announced = &fakeAnnouncer{}
	events := NewChatEvents(f.repo, profile, f.announced)
	f.sessions = NewSessionUsecase(sessionRepo, campaignRepo, f.repo, profile, broker, f.tx, events)
	f.campaigns = NewCampaignUsecase(campaignRepo, sessionRepo, f.repo, f.tx, events)
	f.files = infrastructure.NewLocalFileStorage(t.TempDir(), 1024)
	f.chats = NewChatUsecase(f.repo, sessionRepo, profile, NewMockImageUploader(t), f.files, f.tx)
	require.NoError(t, db.QueryRow(ctx, "SELECT id FROM game_systems LIMIT 1").Scan(&f.systemID))
	return f
}

func (f *roomFixture) session(campaignID string, players ...*entities.Viewer) string {
	f.t.Helper()
	title, format, seats, date := "Room test", dtos.Online, int16(4), time.Now().Add(time.Hour)
	s, err := f.sessions.Create(context.Background(), CreateSessionInput{
		SessionInput: SessionInput{Title: &title, Format: &format, SystemID: &f.systemID, MaxSeats: &seats, ScheduledAt: &date},
		CampaignID:   campaignID,
		Publish:      true,
	}, f.master)
	require.NoError(f.t, err)
	for _, p := range players {
		require.NoError(f.t, f.sessions.Join(context.Background(), s.Id, p))
	}
	return s.Id
}

func (f *roomFixture) campaign() string {
	f.t.Helper()
	title := "Room test"
	c, err := f.campaigns.Create(context.Background(), CampaignInput{Title: &title}, f.master)
	require.NoError(f.t, err)
	return c.ID
}

func (f *roomFixture) tie(campaignID, sessionID string, carry bool) {
	f.t.Helper()
	require.NoError(f.t, f.campaigns.TieSession(context.Background(), campaignID,
		TieSessionInput{SessionID: sessionID, CarryChats: carry}, f.master))
}

func (f *roomFixture) untie(campaignID, sessionID string) {
	f.t.Helper()
	require.NoError(f.t, f.campaigns.UntieSession(context.Background(), campaignID, sessionID, f.master))
}

func (f *roomFixture) create(kind dtos.ChatKind, sessionID string, by *entities.Viewer, with ...*entities.Viewer) string {
	f.t.Helper()
	in := CreateChatInput{SessionID: sessionID, Kind: kind, Title: "Group"}
	for _, v := range with {
		in.MemberIDs = append(in.MemberIDs, v.UserID)
	}
	chat, err := f.chats.CreateChat(context.Background(), in, by)
	require.NoError(f.t, err)
	return chat.ID
}

func (f *roomFixture) group(sessionID string, by *entities.Viewer, with ...*entities.Viewer) string {
	f.t.Helper()
	return f.create(dtos.ChatGroupKind, sessionID, by, with...)
}

func (f *roomFixture) direct(sessionID string, by, with *entities.Viewer) string {
	f.t.Helper()
	return f.create(dtos.ChatDirectKind, sessionID, by, with)
}

func (f *roomFixture) send(chatID string, by *entities.Viewer) error {
	_, err := f.chats.SendMessage(context.Background(), SendMessageInput{ChatID: chatID, Body: "hi"}, by)
	return err
}

func (f *roomFixture) sees(sessionID string, v *entities.Viewer, chatID string) bool {
	f.t.Helper()
	page, err := f.chats.ListForSession(context.Background(), sessionID, v)
	require.NoError(f.t, err)
	return slices.ContainsFunc(page.Chats, func(c dtos.ChatSummary) bool { return c.ID == chatID })
}

func (f *roomFixture) role(chatID string, v *entities.Viewer) string {
	f.t.Helper()
	var role string
	err := f.db.QueryRow(context.Background(),
		"SELECT COALESCE((SELECT role::text FROM chat_members WHERE chat_id = $1 AND user_id = $2), '')", chatID, v.UserID).Scan(&role)
	require.NoError(f.t, err)
	return role
}

func TestGroupIsVisibleToItsMembersOnly(t *testing.T) {
	f := newRoomFixture(t)
	s := f.session("", f.anna, f.boris)
	g := f.group(s, f.anna, f.boris)

	assert.True(t, f.sees(s, f.anna, g))
	assert.True(t, f.sees(s, f.boris, g))
	assert.False(t, f.sees(s, f.master, g), "the master is not in it")
	assert.NoError(t, f.send(g, f.boris))
	assert.ErrorIs(t, f.send(g, f.master), ErrForbidden)
	assert.Equal(t, "owner", f.role(g, f.anna))
}

func TestDirectChatIsOnePerPair(t *testing.T) {
	f := newRoomFixture(t)
	s := f.session("", f.anna, f.boris)

	// Both sides open it at the same moment.
	ids := make([]string, 8)
	var wg sync.WaitGroup
	for i := range ids {
		wg.Go(func() {
			by, with := f.anna, f.boris
			if i%2 == 1 {
				by, with = with, by
			}
			chat, err := f.chats.CreateChat(context.Background(),
				CreateChatInput{SessionID: s, Kind: dtos.ChatDirectKind, MemberIDs: []string{with.UserID}}, by)
			if assert.NoError(t, err) {
				ids[i] = chat.ID
			}
		})
	}
	wg.Wait()
	assert.Len(t, slices.Compact(ids), 1)
}

func TestDirectChatAppearsWithFirstMessage(t *testing.T) {
	f := newRoomFixture(t)
	s := f.session("", f.anna, f.boris)
	d := f.direct(s, f.anna, f.boris)
	assert.True(t, f.sees(s, f.anna, d))
	assert.False(t, f.sees(s, f.boris, d))

	require.NoError(t, f.send(d, f.anna))
	assert.True(t, f.sees(s, f.boris, d))
	assert.NoError(t, f.send(d, f.boris))

	// Opening an unused chat from the other side shows it to both.
	d = f.direct(s, f.master, f.anna)
	assert.Equal(t, d, f.direct(s, f.anna, f.master))
	assert.True(t, f.sees(s, f.anna, d))
	assert.True(t, f.sees(s, f.master, d))
}

func TestCarriedChatsFollowTheTie(t *testing.T) {
	f := newRoomFixture(t)
	c := f.campaign()
	other := f.session(c, f.anna, f.vera)
	s := f.session("", f.anna, f.boris)
	g, d := f.group(s, f.anna, f.boris), f.direct(s, f.anna, f.boris)
	require.NoError(t, f.send(d, f.anna))

	f.tie(c, s, true)
	for _, chat := range []string{g, d} {
		assert.True(t, f.sees(s, f.boris, chat))
		assert.True(t, f.sees(other, f.anna, chat), "seen from every session of the campaign")
		assert.NoError(t, f.send(chat, f.boris))
	}
	assert.Equal(t, d, f.direct(other, f.anna, f.boris), "the carried chat is reused")

	// New chats belong to the campaign and take in people from all its sessions.
	native := f.group(s, f.boris, f.anna, f.vera)
	assert.True(t, f.sees(other, f.vera, native))

	f.untie(c, s)
	for _, chat := range []string{g, d} {
		assert.True(t, f.sees(s, f.boris, chat))
		assert.False(t, f.sees(other, f.anna, chat))
		assert.NoError(t, f.send(chat, f.boris))
	}
	assert.Equal(t, "", f.role(native, f.boris), "no longer in the campaign")
	assert.Contains(t, []string{f.role(native, f.anna), f.role(native, f.vera)}, "owner", "ownership passed on")
}

func TestChatsLeftBehindAreArchivedUntilUntied(t *testing.T) {
	f := newRoomFixture(t)
	c := f.campaign()
	s := f.session("", f.anna, f.boris)
	g, d := f.group(s, f.anna, f.boris), f.direct(s, f.anna, f.boris)

	f.tie(c, s, false)
	for _, chat := range []string{g, d} {
		assert.False(t, f.sees(s, f.anna, chat))
		assert.ErrorIs(t, f.send(chat, f.anna), ErrForbidden)
	}
	assert.NotEqual(t, d, f.direct(s, f.anna, f.boris), "a new one in the campaign")

	f.untie(c, s)
	for _, chat := range []string{g, d} {
		assert.True(t, f.sees(s, f.anna, chat))
		assert.NoError(t, f.send(chat, f.anna))
	}
}

func TestSecondDirectChatOfAPairIsNotCarried(t *testing.T) {
	f := newRoomFixture(t)
	c := f.campaign()
	first, second := f.session("", f.anna, f.boris), f.session("", f.anna, f.boris)
	d1, d2 := f.direct(first, f.anna, f.boris), f.direct(second, f.anna, f.boris)

	f.tie(c, first, true)
	f.tie(c, second, true)
	assert.True(t, f.sees(second, f.anna, d1))
	assert.False(t, f.sees(second, f.anna, d2))

	// Both sessions let go of their chats when the campaign is deleted.
	require.NoError(t, f.campaigns.Delete(context.Background(), c, f.master))
	assert.True(t, f.sees(first, f.anna, d1))
	assert.True(t, f.sees(second, f.anna, d2))
}

func TestDirectChatIsReadOnlyWhenOneSideLeaves(t *testing.T) {
	f := newRoomFixture(t)
	c := f.campaign()
	stays, leaves := f.session(c, f.anna), f.session(c, f.boris)
	d := f.direct(stays, f.anna, f.boris)
	require.NoError(t, f.send(d, f.anna))

	f.untie(c, leaves)
	assert.True(t, f.sees(stays, f.anna, d))
	assert.ErrorIs(t, f.send(d, f.anna), ErrForbidden)
	perms, err := f.chats.GetPermissions(context.Background(), d, f.anna)
	require.NoError(t, err)
	assert.False(t, perms.CanSendMessages)
	readable, err := f.chats.CanAccessChat(context.Background(), d, f.boris)
	require.NoError(t, err)
	assert.False(t, readable)

	f.tie(c, leaves, true)
	assert.NoError(t, f.send(d, f.boris), "back in the campaign")
	assert.NoError(t, f.send(d, f.anna))
}

func TestCarriedChatsOutliveTheirSession(t *testing.T) {
	f := newRoomFixture(t)
	c := f.campaign()
	other := f.session(c, f.anna)
	s := f.session("", f.anna, f.boris)
	g := f.group(s, f.boris, f.anna, f.master)
	f.tie(c, s, true)

	require.NoError(t, f.sessions.Delete(context.Background(), s, f.master))
	assert.True(t, f.sees(other, f.anna, g))
	assert.Equal(t, "", f.role(g, f.boris))
	assert.NoError(t, f.send(g, f.anna))
}

func TestRemovePlayerFromChats(t *testing.T) {
	f := newRoomFixture(t)
	ctx := context.Background()
	c := f.campaign()
	s := f.session("", f.anna, f.boris)
	g, d := f.group(s, f.boris, f.anna), f.direct(s, f.anna, f.boris)
	require.NoError(t, f.send(d, f.anna))
	remove := func(from string) {
		require.NoError(t, f.tx.WithTx(ctx, func(ctx context.Context) error {
			_, err := f.repo.RemovePlayerFromChats(ctx, from, f.boris.UserID)
			return err
		}))
	}

	// Still plays in another session of the campaign, so keeps everything.
	f.session(c, f.boris)
	f.tie(c, s, true)
	remove(s)
	assert.Equal(t, "owner", f.role(g, f.boris))

	f.untie(c, s)
	remove(s)
	assert.Equal(t, "", f.role(g, f.boris))
	assert.Equal(t, "owner", f.role(g, f.anna))
	assert.True(t, f.sees(s, f.anna, d))
	assert.ErrorIs(t, f.send(d, f.anna), ErrForbidden)
}
