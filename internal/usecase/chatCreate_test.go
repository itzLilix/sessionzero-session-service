package usecase

import (
	"context"
	"mime/multipart"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/itzLilix/sessionzero-session-service/internal/entities"
	"github.com/itzLilix/sessionzero-session-service/internal/infrastructure"
	"github.com/itzLilix/sessionzero-shared/dtos"
	"github.com/itzLilix/sessionzero-shared/images"
	"github.com/itzLilix/sessionzero-shared/validation"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

var (
	chatSession = uuid.NewString()
	chatAnna    = uuid.NewString()
	chatBoris   = uuid.NewString()
	chatVera    = uuid.NewString()
)

func newCreateChatUC(t *testing.T, roomUsers ...string) (*chatUsecase, *MockChatRepository, *MockImageUploader, *fakeTx) {
	repo, uploads, tx := NewMockChatRepository(t), NewMockImageUploader(t), &fakeTx{}
	if roomUsers != nil {
		repo.EXPECT().LockSession(mock.Anything, chatSession).Return(nil)
		repo.EXPECT().ListRoomUsers(mock.Anything, chatSession).Return(roomUsers, nil)
	}
	return NewChatUsecase(repo, NewMockSessionRepository(t), NewMockProfileClient(t), uploads, NewMockFileStorage(t), tx), repo, uploads, tx
}

func groupInput(memberIDs ...string) CreateChatInput {
	return CreateChatInput{SessionID: chatSession, Kind: dtos.ChatGroupKind, Title: "Party", MemberIDs: memberIDs}
}

func TestCreateChat_RejectsBadInput(t *testing.T) {
	noTitle, longTitle, general, crowd := groupInput(chatBoris), groupInput(chatBoris), groupInput(chatBoris), groupInput(chatBoris, chatVera)
	noTitle.Title = "  "
	longTitle.Title = strings.Repeat("я", maxTitleLen+1)
	general.Kind = dtos.ChatGeneralKind
	crowd.Kind = dtos.ChatDirectKind

	for name, tc := range map[string]struct {
		in          CreateChatInput
		field, code string
	}{
		"no title":          {noTitle, "title", validation.Required},
		"long title":        {longTitle, "title", validation.TooLong},
		"general chat":      {general, "kind", validation.InvalidValue},
		"direct with two":   {crowd, "memberIds", validation.TooMany},
		"nobody":            {groupInput(), "memberIds", validation.Required},
		"only the creator":  {groupInput(chatAnna), "memberIds", validation.Required},
		"malformed user id": {groupInput("bob"), "memberIds", validation.InvalidValue},
	} {
		t.Run(name, func(t *testing.T) {
			uc, _, _, _ := newCreateChatUC(t) // strict mock: nothing is written
			_, err := uc.CreateChat(context.Background(), tc.in, &entities.Viewer{UserID: chatAnna})
			require.ErrorIs(t, err, ErrInvalidData)
			fields := validation.From(err)
			require.Len(t, fields, 1)
			assert.Equal(t, tc.field, fields[0].Field)
			assert.Equal(t, tc.code, fields[0].Code)
		})
	}
}

func TestCreateChat_ParticipantsOnly(t *testing.T) {
	uc, _, _, tx := newCreateChatUC(t, chatAnna, chatBoris)
	_, err := uc.CreateChat(context.Background(), groupInput(chatBoris, chatVera), &entities.Viewer{UserID: chatAnna})
	assert.ErrorIs(t, err, ErrInvalidData)
	assert.False(t, tx.committed)

	// An admin who doesn't play gets no exception.
	uc, _, _, tx = newCreateChatUC(t, chatAnna, chatBoris)
	_, err = uc.CreateChat(context.Background(), groupInput(chatBoris), &entities.Viewer{UserID: chatVera, Role: dtos.AdminRole})
	assert.ErrorIs(t, err, ErrForbidden)
	assert.False(t, tx.committed)
}

func TestCreateChat_GroupWithPicture(t *testing.T) {
	uc, repo, uploads, tx := newCreateChatUC(t, chatAnna, chatBoris)
	url, want := "http://x/uploads/chats/1.png", &dtos.ChatSummary{ID: "chat"}
	uploads.EXPECT().Upload(mock.Anything, "chats").Return(url, nil)
	repo.EXPECT().CreateGroupChat(mock.Anything, &infrastructure.CreateGroupChatParams{
		SessionID: chatSession, OwnerID: chatAnna, MemberIDs: []string{chatBoris}, Title: "Party", PictureURL: &url,
	}).Return("chat", nil)
	repo.EXPECT().SaveEvent(mock.Anything, "chat", &dtos.ChatEvent{Type: dtos.EventGroupCreated, ActorID: chatAnna}).Return(nil, nil)
	repo.EXPECT().GetSessionChat(mock.Anything, chatSession, "chat", chatAnna).Return(want, nil)

	in := groupInput(chatBoris, chatBoris, chatAnna)
	in.Title, in.Picture = " Party ", &multipart.FileHeader{}
	got, err := uc.CreateChat(context.Background(), in, &entities.Viewer{UserID: chatAnna})
	require.NoError(t, err)
	assert.Equal(t, want, got)
	assert.True(t, tx.committed)
}

func TestCreateChat_BadPicture(t *testing.T) {
	uc, _, uploads, tx := newCreateChatUC(t, chatAnna, chatBoris)
	uploads.EXPECT().Upload(mock.Anything, "chats").Return("", images.ErrFileTooLarge)

	in := groupInput(chatBoris)
	in.Picture = &multipart.FileHeader{}
	_, err := uc.CreateChat(context.Background(), in, &entities.Viewer{UserID: chatAnna})
	assert.ErrorIs(t, err, ErrFileTooLarge)
	assert.False(t, tx.committed)
}
