package usecase

import (
	"context"
	"errors"
	"testing"

	"github.com/itzLilix/sessionzero-session-service/internal/infrastructure"
	"github.com/itzLilix/sessionzero-shared/dtos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
)

const testPlayerID = "7a1e4c2b-9d3f-4b8a-a5c6-1f2e3d4c5b6a"

type playerDeps struct {
	createDeps
	profile *MockProfileClient
}

func newPlayersUC(t *testing.T) (*sessionUsecase, playerDeps) {
	uc, d := newCreateUC(t)
	profile := NewMockProfileClient(t)
	uc.profile = profile
	return uc, playerDeps{d, profile}
}

func publishedSession() *dtos.Session {
	return &dtos.Session{Id: "s1", MasterID: "m1", Status: dtos.Published, MaxSeats: 4}
}

func TestAddPlayers_RejectsBadIDs(t *testing.T) {
	for name, id := range map[string]string{"not a uuid": "bob", "unknown user": testPlayerID} {
		uc, d := newPlayersUC(t)
		d.sessions.EXPECT().GetByID(mock.Anything, "s1").Return(publishedSession(), nil)
		d.profile.EXPECT().GetBriefs(mock.Anything, []string{testPlayerID}).Return(map[string]dtos.UserBrief{}, nil).Maybe()

		err := uc.AddPlayers(context.Background(), "s1", []string{id}, testMaster)
		assert.ErrorIs(t, err, ErrInvalidData, name)
		assert.False(t, d.tx.committed, name)
	}
}

func TestAddPlayers_ChatFailureRollsBack(t *testing.T) {
	uc, d := newPlayersUC(t)
	d.sessions.EXPECT().GetByID(mock.Anything, "s1").Return(publishedSession(), nil)
	d.profile.EXPECT().GetBriefs(mock.Anything, []string{testPlayerID}).
		Return(map[string]dtos.UserBrief{testPlayerID: {ID: testPlayerID}}, nil)
	d.sessions.EXPECT().AddPlayers(mock.Anything, "s1", []string{testPlayerID}).Return([]string{testPlayerID}, nil)
	d.chats.EXPECT().SyncChatMembers(mock.Anything, "s1").Return(errors.New("db down"))

	err := uc.AddPlayers(context.Background(), "s1", []string{testPlayerID}, testMaster)
	assert.ErrorIs(t, err, ErrInternal)
	assert.False(t, d.tx.committed)
}

func TestUntieSession_NotTiedIsNotFound(t *testing.T) {
	campaigns, chats, tx := NewMockCampaignRepository(t), NewMockChatRepository(t), &fakeTx{}
	sessions := NewMockSessionRepository(t)
	uc := NewCampaignUsecase(campaigns, sessions, chats, tx, NewChatEvents(chats, NewMockProfileClient(t), &fakeAnnouncer{}))
	sessions.EXPECT().GetByID(mock.Anything, "s1").Return(&dtos.Session{Id: "s1", Status: dtos.Draft}, nil)
	campaigns.EXPECT().GetByID(mock.Anything, "c1").Return(&dtos.Campaign{ID: "c1", MasterID: "m1"}, nil)
	chats.EXPECT().RemoveFromCampaignChats(mock.Anything, "s1").Return(nil, nil)
	campaigns.EXPECT().UntieSession(mock.Anything, "c1", "s1").Return(infrastructure.ErrNotFound)

	err := uc.UntieSession(context.Background(), "c1", "s1", testMaster)
	assert.ErrorIs(t, err, ErrNotFound)
	assert.NotErrorIs(t, err, ErrInternal)
	assert.False(t, tx.committed)
}
