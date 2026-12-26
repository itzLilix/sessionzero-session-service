package usecase

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/itzLilix/sessionzero-session-service/internal/entities"
	"github.com/itzLilix/sessionzero-session-service/internal/infrastructure"
	"github.com/itzLilix/sessionzero-shared/dtos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// fakeTx runs the function in place and records how the transaction ended.
type fakeTx struct{ committed bool }

func (tx *fakeTx) WithTx(ctx context.Context, fn func(context.Context) error) error {
	err := fn(ctx)
	tx.committed = err == nil
	return err
}

type createDeps struct {
	sessions  *MockSessionRepository
	campaigns *MockCampaignRepository
	chats     *MockChatRepository
	stats     *MockProfileBroker
	tx        *fakeTx
}

// The mocks are strict: a call that a test does not expect fails it.
func newCreateUC(t *testing.T) (*sessionUsecase, createDeps) {
	d := createDeps{NewMockSessionRepository(t), NewMockCampaignRepository(t), NewMockChatRepository(t), NewMockProfileBroker(t), &fakeTx{}}
	profile := NewMockProfileClient(t)
	events := NewChatEvents(d.chats, profile, &fakeAnnouncer{})
	return NewSessionUsecase(d.sessions, d.campaigns, d.chats, profile, d.stats, d.tx, events), d
}

func createInput(campaignID string, publish bool) CreateSessionInput {
	title, format, system, seats, date := "Title", dtos.Online, "sys", int16(4), time.Now().Add(time.Hour)
	return CreateSessionInput{
		SessionInput: SessionInput{Title: &title, Format: &format, SystemID: &system, MaxSeats: &seats, ScheduledAt: &date},
		CampaignID:   campaignID,
		Publish:      publish,
	}
}

var (
	testMaster  = &entities.Viewer{UserID: "m1"}
	testSession = &dtos.Session{Id: "s1", Title: "Title", MasterID: "m1", Type: dtos.OneshotType}
)

func TestCreateSession_Draft(t *testing.T) {
	uc, d := newCreateUC(t)
	d.sessions.EXPECT().Create(mock.Anything, mock.Anything).Return(testSession, nil)
	d.chats.EXPECT().InitGeneralChat(mock.Anything, "s1", dtos.OneshotType).Return(nil)

	s, err := uc.Create(context.Background(), createInput("", false), testMaster)
	require.NoError(t, err)
	assert.Equal(t, "s1", s.Id)
	assert.True(t, d.tx.committed)
}

func TestCreateSession_TiedAndPublished(t *testing.T) {
	uc, d := newCreateUC(t)
	final := &dtos.Session{Id: "s1", MasterID: "m1", Type: dtos.CampaignType, Status: dtos.Published}
	d.campaigns.EXPECT().GetByID(mock.Anything, "c1").Return(&dtos.Campaign{ID: "c1", MasterID: "m1"}, nil)
	d.sessions.EXPECT().Create(mock.Anything, mock.Anything).Return(testSession, nil)
	d.chats.EXPECT().InitGeneralChat(mock.Anything, "s1", dtos.OneshotType).Return(nil)
	d.campaigns.EXPECT().TieSession(mock.Anything, mock.MatchedBy(func(p *infrastructure.TieSessionParams) bool {
		return p.CampaignID == "c1" && p.SessionID == "s1"
	})).Return(nil)
	d.chats.EXPECT().MoveSessionChats(mock.Anything, "s1", "c1", false).Return(nil)
	d.chats.EXPECT().SyncChatMembers(mock.Anything, "s1").Return(nil)
	d.chats.EXPECT().GetGeneralChat(mock.Anything, "s1").Return("general", "Title", nil)
	d.chats.EXPECT().SaveEvent(mock.Anything, "general", &dtos.ChatEvent{Type: dtos.EventSessionTied, SessionTitle: "Title"}).
		Return(&dtos.MessagePayload{Event: &dtos.ChatEvent{Type: dtos.EventSessionTied}}, nil)
	d.chats.EXPECT().ListMemberIDs(mock.Anything, "general").Return(nil, nil)
	d.sessions.EXPECT().UpdateStatus(mock.Anything, "s1", dtos.Published).Return(nil)
	d.sessions.EXPECT().GetByID(mock.Anything, "s1").Return(final, nil)
	d.sessions.EXPECT().CountMasterStat(mock.Anything, "m1").Return(3, nil)
	d.stats.EXPECT().UpdateStats(mock.Anything, map[string]int{"m1": 3}, dtos.HostedStatName).Return(nil)

	s, err := uc.Create(context.Background(), createInput("c1", true), testMaster)
	require.NoError(t, err)
	assert.Equal(t, final, s)
}

func TestCreateSession_RejectedBeforeAnyWrite(t *testing.T) {
	offline := dtos.Offline
	past := time.Now().Add(-time.Hour)

	noDate := createInput("", true)
	noDate.ScheduledAt = nil
	inPast := createInput("", true)
	inPast.ScheduledAt = &past
	noAddress := createInput("", true)
	noAddress.Format = &offline

	for name, in := range map[string]CreateSessionInput{"no date": noDate, "past date": inPast, "offline without address": noAddress} {
		uc, d := newCreateUC(t)
		_, err := uc.Create(context.Background(), in, testMaster)
		assert.ErrorIs(t, err, ErrInvalidData, name)
		assert.False(t, d.tx.committed, name)
	}
}

func TestCreateSession_ForeignCampaign(t *testing.T) {
	for _, v := range []*entities.Viewer{testMaster, {UserID: "admin", Role: dtos.AdminRole}} {
		uc, d := newCreateUC(t)
		d.campaigns.EXPECT().GetByID(mock.Anything, "c1").Return(&dtos.Campaign{ID: "c1", MasterID: "other"}, nil)

		_, err := uc.Create(context.Background(), createInput("c1", false), v)
		assert.ErrorIs(t, err, ErrForbidden)
	}
}

func TestCreateSession_LateFailureRollsBack(t *testing.T) {
	uc, d := newCreateUC(t)
	d.sessions.EXPECT().Create(mock.Anything, mock.Anything).Return(testSession, nil)
	d.chats.EXPECT().InitGeneralChat(mock.Anything, "s1", dtos.OneshotType).Return(nil)
	d.sessions.EXPECT().UpdateStatus(mock.Anything, "s1", dtos.Published).Return(errors.New("db down"))

	_, err := uc.Create(context.Background(), createInput("", true), testMaster)
	assert.ErrorIs(t, err, ErrInternal)
	assert.False(t, d.tx.committed)
}
