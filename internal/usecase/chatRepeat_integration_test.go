package usecase

import (
	"context"
	"slices"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/itzLilix/sessionzero-session-service/internal/entities"
	"github.com/itzLilix/sessionzero-shared/dtos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func (f *roomFixture) sendWithNonce(chatID, body, nonce string, by *entities.Viewer, files ...string) (*dtos.MessagePayload, error) {
	return f.chats.SendMessage(context.Background(),
		SendMessageInput{ChatID: chatID, Body: body, ClientNonce: nonce, AttachmentIDs: files}, by)
}

// history returns the messages of the chat without events.
func (f *roomFixture) history(chatID string, by *entities.Viewer) []dtos.MessagePayload {
	f.t.Helper()
	page, err := f.chats.ListMessages(context.Background(), &ListMessagesInput{ChatID: chatID}, by)
	require.NoError(f.t, err)
	return slices.DeleteFunc(page.Messages, func(m dtos.MessagePayload) bool { return m.Event != nil })
}

func TestRepeatedMessageSavedOnce(t *testing.T) {
	f, ctx := newRoomFixture(t), context.Background()
	chat := f.group(f.session("", f.anna, f.boris), f.anna, f.boris)
	nonce, file := uuid.NewString(), f.upload(chat, "a.txt", "text", f.anna)

	first, err := f.sendWithNonce(chat, "<@"+f.boris.UserID+">", nonce, f.anna, file.ID)
	require.NoError(t, err)
	assert.False(t, first.Repeated)
	assert.Equal(t, nonce, first.ClientNonce)

	again, err := f.sendWithNonce(chat, "<@"+f.boris.UserID+">", nonce, f.anna, file.ID)
	require.NoError(t, err, "its file is not refused as already sent")
	assert.True(t, again.Repeated)
	assert.Equal(t, first.ID, again.ID)
	assert.Equal(t, nonce, again.ClientNonce)
	assert.Equal(t, first.Attachments, again.Attachments)
	assert.Len(t, f.history(chat, f.anna), 1)

	assert.Equal(t, nonce, f.history(chat, f.anna)[0].ClientNonce)
	assert.Empty(t, f.history(chat, f.boris)[0].ClientNonce, "for the sender only")
	one, err := f.chats.GetMessageById(ctx, chat, first.ID, f.boris)
	require.NoError(t, err)
	assert.Empty(t, one.ClientNonce)
}

func TestRepeatedMessageAtOnce(t *testing.T) {
	f := newRoomFixture(t)
	chat := f.group(f.session("", f.anna, f.boris), f.anna, f.boris)
	nonce := uuid.NewString()

	const n = 8
	sent, errs := make([]*dtos.MessagePayload, n), make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sent[i], errs[i] = f.sendWithNonce(chat, "hi", nonce, f.anna)
		}()
	}
	wg.Wait()

	saved := 0
	for i := range n {
		require.NoError(t, errs[i])
		assert.Equal(t, sent[0].ID, sent[i].ID)
		if !sent[i].Repeated {
			saved++
		}
	}
	assert.Equal(t, 1, saved)
	assert.Len(t, f.history(chat, f.anna), 1)
}

func TestNonceSeparatesMessages(t *testing.T) {
	f, ctx := newRoomFixture(t), context.Background()
	session := f.session("", f.anna, f.boris)
	chat, other := f.group(session, f.anna, f.boris), f.direct(session, f.anna, f.boris)
	nonce := uuid.NewString()

	first, err := f.sendWithNonce(chat, "hi", nonce, f.anna)
	require.NoError(t, err)
	fresh := func(why, chatID, nonce string, by *entities.Viewer) {
		t.Helper()
		msg, err := f.sendWithNonce(chatID, "hi", nonce, by)
		require.NoError(t, err, why)
		assert.False(t, msg.Repeated, why)
		assert.NotEqual(t, first.ID, msg.ID, why)
	}
	fresh("another sender", chat, nonce, f.boris)
	fresh("another chat", other, nonce, f.anna)
	fresh("no nonce", chat, "", f.anna)
	fresh("no nonce again", chat, "", f.anna)
	require.NoError(t, f.chats.DeleteMessage(ctx, chat, first.ID, f.anna))
	fresh("after deletion", chat, nonce, f.anna)

	_, err = f.sendWithNonce(chat, "hi", "nonsense", f.anna)
	assert.ErrorIs(t, err, ErrInvalidData)
}
