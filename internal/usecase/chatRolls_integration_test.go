package usecase

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/itzLilix/sessionzero-session-service/internal/dice"
	"github.com/itzLilix/sessionzero-session-service/internal/entities"
	"github.com/itzLilix/sessionzero-shared/dtos"
	"github.com/itzLilix/sessionzero-shared/validation"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func (f *roomFixture) roll(chatID, formula, caption string, by *entities.Viewer) *dtos.MessagePayload {
	f.t.Helper()
	msg, err := f.chats.SendMessage(context.Background(),
		SendMessageInput{ChatID: chatID, Formula: formula, Body: caption}, by)
	require.NoError(f.t, err)
	return msg
}

func TestRollIsSavedWithItsMessage(t *testing.T) {
	f, ctx := newRoomFixture(t), context.Background()
	session := f.session("", f.anna, f.boris)
	chat := f.group(session, f.anna, f.boris)

	msg := f.roll(chat, "2D20kh + d%-3", "Attack", f.boris)
	require.NotNil(t, msg.Roll)
	assert.Equal(t, "Attack", msg.Body)
	assert.Equal(t, "2d20kh1+d100-3", msg.Roll.Formula)
	require.Len(t, msg.Roll.Terms, 3)
	assert.Len(t, msg.Roll.Terms[0].Dice, 2)

	assert.Equal(t, msg.Roll, f.history(chat, f.anna)[0].Roll, "the others see the same")
	one, err := f.chats.GetMessageById(ctx, chat, msg.ID, f.anna)
	require.NoError(t, err)
	assert.Equal(t, msg.Roll, one.Roll)

	list, err := f.chats.ListForSession(ctx, session, f.anna)
	require.NoError(t, err)
	for _, c := range list.Chats {
		if c.ID == chat {
			assert.Equal(t, msg.Roll.Summary(), c.LastMessage.Roll)
		}
	}

	reply, err := f.chats.SendMessage(ctx, SendMessageInput{ChatID: chat, Body: "wow", ReplyToID: &msg.ID}, f.anna)
	require.NoError(t, err)
	assert.Nil(t, reply.Roll)
	assert.Equal(t, msg.Roll.Summary(), reply.ReplyTo.Roll)
	assert.Equal(t, msg.Roll.Summary(), f.history(chat, f.anna)[0].ReplyTo.Roll)

	// Without a caption, and not in the previews of replies once deleted.
	assert.Empty(t, f.roll(chat, "d6", "", f.boris).Body)
	require.NoError(t, f.chats.DeleteMessage(ctx, chat, msg.ID, f.anna))
	replied, err := f.chats.GetMessageById(ctx, chat, reply.ID, f.anna)
	require.NoError(t, err)
	assert.True(t, replied.ReplyTo.Deleted)
	assert.Nil(t, replied.ReplyTo.Roll)
}

func TestRollCantBeRedone(t *testing.T) {
	f, ctx := newRoomFixture(t), context.Background()
	chat := f.group(f.session("", f.anna, f.boris), f.anna, f.boris) // owned by anna

	nonce := uuid.NewString()
	again := SendMessageInput{ChatID: chat, Formula: "10d1000", ClientNonce: nonce}
	first, err := f.chats.SendMessage(ctx, again, f.boris)
	require.NoError(t, err)
	second, err := f.chats.SendMessage(ctx, again, f.boris)
	require.NoError(t, err)
	assert.True(t, second.Repeated)
	assert.Equal(t, first.Roll, second.Roll)

	_, err = f.chats.EditMessage(ctx, EditMessageInput{ChatID: chat, MessageID: first.ID, Body: "x"}, f.boris)
	assert.ErrorIs(t, err, ErrForbidden)
	assert.ErrorIs(t, f.chats.DeleteMessage(ctx, chat, first.ID, f.boris), ErrForbidden)
	assert.NoError(t, f.chats.DeleteMessage(ctx, chat, first.ID, f.anna), "with the permission")

	own := f.roll(chat, "d20", "", f.anna)
	_, err = f.chats.EditMessage(ctx, EditMessageInput{ChatID: chat, MessageID: own.ID, Body: "x"}, f.anna)
	assert.ErrorIs(t, err, ErrForbidden)
}

func TestRollRejected(t *testing.T) {
	f, ctx := newRoomFixture(t), context.Background()
	chat := f.group(f.session("", f.anna, f.boris, f.vera), f.anna, f.boris)
	file := f.upload(chat, "a.txt", "text", f.anna)

	_, err := f.chats.SendMessage(ctx, SendMessageInput{ChatID: chat, Formula: "101d6"}, f.anna)
	assert.ErrorIs(t, err, ErrInvalidData)
	assert.Equal(t, dice.TooManyDice, validation.From(err)[0].Code)
	_, err = f.chats.SendMessage(ctx, SendMessageInput{ChatID: chat, Formula: "d6", AttachmentIDs: []string{file.ID}}, f.anna)
	assert.ErrorIs(t, err, ErrInvalidData)
	_, err = f.chats.SendMessage(ctx, SendMessageInput{ChatID: chat, Formula: "d6"}, f.vera)
	assert.ErrorIs(t, err, ErrForbidden, "not in the chat")
	assert.Empty(t, f.history(chat, f.anna))
}
