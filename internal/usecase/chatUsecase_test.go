package usecase

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/itzLilix/sessionzero-session-service/internal/entities"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testChatID = "3f2b8c1e-5d4a-4c7b-9e21-0a1b2c3d4e5f"

func newChatUC(t *testing.T) (*chatUsecase, *MockChatRepository) {
	repo := NewMockChatRepository(t)
	return NewChatUsecase(repo, NewMockSessionRepository(t), NewMockProfileClient(t), NewMockImageUploader(t), NewMockFileStorage(t), &fakeTx{}), repo
}

func TestCanAccessChat_FollowsRepository(t *testing.T) {
	for _, want := range []bool{true, false} {
		uc, repo := newChatUC(t)
		repo.EXPECT().CanAccessChat(context.Background(), testChatID, "u1").Return(want, nil)

		got, err := uc.CanAccessChat(context.Background(), testChatID, &entities.Viewer{UserID: "u1"})
		require.NoError(t, err)
		assert.Equal(t, want, got)
	}
}

// The strict mock fails the test if the repository is reached.
func TestCanAccessChat_DeniesWithoutQuery(t *testing.T) {
	uc, _ := newChatUC(t)

	got, err := uc.CanAccessChat(context.Background(), testChatID, nil)
	require.NoError(t, err)
	assert.False(t, got, "anonymous viewer")

	got, err = uc.CanAccessChat(context.Background(), "not-a-uuid", &entities.Viewer{UserID: "u1"})
	require.NoError(t, err)
	assert.False(t, got, "malformed chat id")
}

func TestCanAccessChat_RepoErrorDenies(t *testing.T) {
	uc, repo := newChatUC(t)
	repo.EXPECT().CanAccessChat(context.Background(), testChatID, "u1").Return(false, errors.New("db down"))

	got, err := uc.CanAccessChat(context.Background(), testChatID, &entities.Viewer{UserID: "u1"})
	assert.ErrorIs(t, err, ErrInternal)
	assert.False(t, got)
}

func TestChatReads_ForbiddenForOutsider(t *testing.T) {
	ctx := context.Background()
	v := &entities.Viewer{UserID: "outsider"}
	uc, repo := newChatUC(t)
	repo.EXPECT().CanAccessChat(ctx, testChatID, "outsider").Return(false, nil)

	_, err := uc.ListMessages(ctx, &ListMessagesInput{ChatID: testChatID}, v)
	assert.ErrorIs(t, err, ErrForbidden)
	_, err = uc.GetMessageById(ctx, testChatID, "m1", v)
	assert.ErrorIs(t, err, ErrForbidden)
	_, err = uc.ListPinned(ctx, testChatID, v)
	assert.ErrorIs(t, err, ErrForbidden)
}

// The strict mock fails the test if anything past the write check is reached.
func TestChatWrites_ForbiddenWithoutWriteAccess(t *testing.T) {
	ctx := context.Background()
	v := &entities.Viewer{UserID: "u1"}
	uc, repo := newChatUC(t)
	repo.EXPECT().CanWrite(ctx, testChatID, "u1").Return(false, nil)

	_, err := uc.SendMessage(ctx, SendMessageInput{ChatID: testChatID, Body: "hi"}, v)
	assert.ErrorIs(t, err, ErrForbidden)
	_, err = uc.EditMessage(ctx, EditMessageInput{ChatID: testChatID, MessageID: "m1", Body: "hi"}, v)
	assert.ErrorIs(t, err, ErrForbidden)
	_, err = uc.SetPinned(ctx, testChatID, "m1", true, v)
	assert.ErrorIs(t, err, ErrForbidden)
	assert.ErrorIs(t, uc.DeleteMessage(ctx, testChatID, "m1", v), ErrForbidden)
}

// The strict mock fails the test if the repository is reached.
func TestChatMessages_TooLong(t *testing.T) {
	ctx := context.Background()
	v := &entities.Viewer{UserID: "u1"}
	uc, repo := newChatUC(t)
	long := strings.Repeat("я", maxMessageLength+1)

	_, err := uc.SendMessage(ctx, SendMessageInput{ChatID: testChatID, Body: long}, v)
	assert.ErrorIs(t, err, ErrInvalidData)
	_, err = uc.EditMessage(ctx, EditMessageInput{ChatID: testChatID, MessageID: "m1", Body: long}, v)
	assert.ErrorIs(t, err, ErrInvalidData)

	// Characters are counted, not bytes.
	repo.EXPECT().CanWrite(ctx, testChatID, "u1").Return(false, nil)
	_, err = uc.SendMessage(ctx, SendMessageInput{ChatID: testChatID, Body: long[len("я"):]}, v)
	assert.ErrorIs(t, err, ErrForbidden)
}
