package usecase

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/itzLilix/sessionzero-session-service/internal/entities"
	"github.com/itzLilix/sessionzero-session-service/internal/infrastructure"
	"github.com/itzLilix/sessionzero-shared/dtos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func (f *roomFixture) upload(chatID, name, content string, by *entities.Viewer) *dtos.Attachment {
	f.t.Helper()
	file, err := f.chats.UploadFile(context.Background(), UploadChatFileInput{
		ChatID: chatID, FileName: name, Size: int64(len(content)), Content: strings.NewReader(content),
	}, by)
	require.NoError(f.t, err)
	return file
}

func (f *roomFixture) sendFiles(chatID, body string, by *entities.Viewer, ids ...string) (*dtos.MessagePayload, error) {
	return f.chats.SendMessage(context.Background(), SendMessageInput{ChatID: chatID, Body: body, AttachmentIDs: ids}, by)
}

func (f *roomFixture) open(chatID, fileID string, by *entities.Viewer) error {
	file, err := f.chats.OpenFile(context.Background(), chatID, fileID, by)
	if err == nil {
		file.Content.Close()
	}
	return err
}

func (f *roomFixture) stored(fileID string) bool {
	file, err := f.files.Open(fileID)
	if err != nil {
		require.ErrorIs(f.t, err, infrastructure.ErrNotFound)
		return false
	}
	file.Close()
	return true
}

func TestFilesSentAndRead(t *testing.T) {
	f, ctx := newRoomFixture(t), context.Background()
	session := f.session("", f.anna, f.boris, f.vera)
	chat := f.group(session, f.anna, f.boris)

	b := f.upload(chat, "b.txt", "second", f.anna)
	a := f.upload(chat, "a.txt", "first", f.anna)
	assert.ErrorIs(t, f.open(chat, a.ID, f.anna), ErrNotFound, "not sent yet")

	msg, err := f.sendFiles(chat, "", f.anna, a.ID, b.ID)
	require.NoError(t, err)
	assert.Equal(t, []dtos.Attachment{*a, *b}, msg.Attachments)

	page, err := f.chats.ListMessages(ctx, &ListMessagesInput{ChatID: chat}, f.boris)
	require.NoError(t, err)
	require.Len(t, page.Messages, 2, "with the event of joining")
	assert.Equal(t, msg.Attachments, page.Messages[0].Attachments, "keeps the order")

	file, err := f.chats.OpenFile(ctx, chat, b.ID, f.boris)
	require.NoError(t, err)
	content, err := io.ReadAll(file.Content)
	file.Content.Close()
	require.NoError(t, err)
	assert.Equal(t, "second", string(content))

	assert.ErrorIs(t, f.open(chat, a.ID, f.vera), ErrForbidden, "not a member")
	other := f.group(session, f.vera, f.boris)
	assert.ErrorIs(t, f.open(other, a.ID, f.vera), ErrNotFound, "through another chat")
}

func TestFilesOnlyOwnUnsentCanBeAttached(t *testing.T) {
	f := newRoomFixture(t)
	session := f.session("", f.anna, f.boris)
	chat, other := f.group(session, f.anna, f.boris), f.direct(session, f.anna, f.boris)
	file := f.upload(chat, "a.txt", "text", f.anna)

	_, err := f.sendFiles(chat, "", f.boris, file.ID)
	assert.ErrorIs(t, err, ErrInvalidData, "someone else's")
	_, err = f.sendFiles(other, "", f.anna, file.ID)
	assert.ErrorIs(t, err, ErrInvalidData, "from another chat")
	_, err = f.sendFiles(chat, "", f.anna, file.ID, file.ID)
	assert.ErrorIs(t, err, ErrInvalidData, "twice in a message")
	_, err = f.sendFiles(chat, "", f.anna, "nonsense")
	assert.ErrorIs(t, err, ErrInvalidData)
	_, err = f.sendFiles(chat, "", f.anna, make([]string, maxAttachments+1)...)
	assert.ErrorIs(t, err, ErrInvalidData, "too many")

	_, err = f.sendFiles(chat, "", f.anna, file.ID)
	require.NoError(t, err, "failed attempts leave the file unsent")
	_, err = f.sendFiles(chat, "", f.anna, file.ID)
	assert.ErrorIs(t, err, ErrInvalidData, "already sent")
}

func TestFilesUploadRejected(t *testing.T) {
	f, ctx := newRoomFixture(t), context.Background()
	session := f.session("", f.anna, f.boris, f.vera)
	chat := f.group(session, f.anna, f.boris)
	try := func(size int, content string, by *entities.Viewer) error {
		_, err := f.chats.UploadFile(ctx, UploadChatFileInput{
			ChatID: chat, FileName: "a", Size: int64(size), Content: strings.NewReader(content),
		}, by)
		return err
	}

	assert.ErrorIs(t, try(1, "a", f.vera), ErrForbidden)
	assert.ErrorIs(t, try(0, "", f.boris), ErrInvalidData, "empty")
	assert.ErrorIs(t, try(10, "half", f.boris), ErrInvalidData, "cut short")
	assert.ErrorIs(t, try(1025, strings.Repeat("a", 1025), f.boris), ErrFileTooLarge)
	assert.NoError(t, try(1024, strings.Repeat("a", 1024), f.boris))

	_, err := f.db.Exec(ctx, `
		INSERT INTO chat_role_permissions (chat_id, role, can_send_files) VALUES ($1, 'member', FALSE)
		ON CONFLICT (chat_id, role) DO UPDATE SET can_send_files = FALSE`, chat)
	require.NoError(t, err)
	assert.ErrorIs(t, try(1, "a", f.boris), ErrForbidden, "files are not allowed")
	assert.NoError(t, f.send(chat, f.boris), "text still is")
}

func TestFilesDeleted(t *testing.T) {
	f, ctx := newRoomFixture(t), context.Background()
	chat := f.group(f.session("", f.anna, f.boris), f.anna, f.boris)

	sent, unsent := f.upload(chat, "a", "a", f.anna), f.upload(chat, "b", "b", f.anna)
	msg, err := f.sendFiles(chat, "caption", f.anna, sent.ID)
	require.NoError(t, err)

	assert.ErrorIs(t, f.chats.DiscardFile(ctx, chat, sent.ID, f.anna), ErrNotFound, "already sent")
	assert.ErrorIs(t, f.chats.DiscardFile(ctx, chat, unsent.ID, f.boris), ErrNotFound, "someone else's")
	require.NoError(t, f.chats.DiscardFile(ctx, chat, unsent.ID, f.anna))
	assert.False(t, f.stored(unsent.ID))

	edited, err := f.chats.EditMessage(ctx, EditMessageInput{ChatID: chat, MessageID: msg.ID}, f.anna)
	require.NoError(t, err, "the caption can be erased")
	assert.Len(t, edited.Attachments, 1)

	require.True(t, f.stored(sent.ID))
	require.NoError(t, f.chats.DeleteMessage(ctx, chat, msg.ID, f.anna))
	assert.False(t, f.stored(sent.ID))
	assert.ErrorIs(t, f.open(chat, sent.ID, f.anna), ErrNotFound)
}

func TestFilesImageDimensions(t *testing.T) {
	f, ctx := newRoomFixture(t), context.Background()
	chat := f.group(f.session("", f.anna, f.boris), f.anna, f.boris)

	var ids []string
	for _, in := range []UploadChatFileInput{
		{FileName: "a.png", Width: 640, Height: 480},
		{FileName: "unknown.png"},
		{FileName: "absurd.png", Width: 1 << 20, Height: 1},
		{FileName: "not an image.pdf", Width: 640, Height: 480},
	} {
		in.ChatID, in.Size, in.Content = chat, 1, strings.NewReader("a")
		file, err := f.chats.UploadFile(ctx, in, f.anna)
		require.NoError(t, err)
		ids = append(ids, file.ID)
	}
	sent, err := f.sendFiles(chat, "", f.anna, ids...)
	require.NoError(t, err)

	msg, err := f.chats.GetMessageById(ctx, chat, sent.ID, f.boris)
	require.NoError(t, err)
	assert.Equal(t, sent.Attachments, msg.Attachments)
	require.NotNil(t, msg.Attachments[0].Width)
	assert.Equal(t, [2]int{640, 480}, [2]int{*msg.Attachments[0].Width, *msg.Attachments[0].Height})
	for _, a := range msg.Attachments[1:] {
		assert.Nil(t, a.Width, a.FileName)
		assert.Nil(t, a.Height, a.FileName)
	}
}

func TestFilesMediaDetails(t *testing.T) {
	f, ctx := newRoomFixture(t), context.Background()
	chat := f.group(f.session("", f.anna, f.boris), f.anna, f.boris)

	var ids []string
	for _, in := range []UploadChatFileInput{
		{FileName: "a.mp4", Width: 640, Height: 480, DurationMs: 1500},
		{FileName: "a.mp3", Width: 640, Height: 480, DurationMs: 1500},
		{FileName: "a.png", DurationMs: 1500},
		{FileName: "negative.mp3", DurationMs: -1},
		{FileName: "absurd.mp3", DurationMs: maxDurationMs + 1},
	} {
		in.ChatID, in.Size, in.Content = chat, 1, strings.NewReader("a")
		file, err := f.chats.UploadFile(ctx, in, f.anna)
		require.NoError(t, err)
		ids = append(ids, file.ID)
	}
	sent, err := f.sendFiles(chat, "", f.anna, ids...)
	require.NoError(t, err)

	msg, err := f.chats.GetMessageById(ctx, chat, sent.ID, f.boris)
	require.NoError(t, err)
	got := msg.Attachments
	assert.Equal(t, sent.Attachments, got)

	require.NotNil(t, got[0].DurationMs)
	assert.Equal(t, 1500, *got[0].DurationMs)
	assert.NotNil(t, got[0].Width, "videos have dimensions")
	require.NotNil(t, got[1].DurationMs)
	assert.Equal(t, 1500, *got[1].DurationMs)
	assert.Nil(t, got[1].Width, "audio has none")
	for _, a := range got[2:] {
		assert.Nil(t, a.DurationMs, a.FileName)
	}
}

func TestFilesAbandonedAreDeleted(t *testing.T) {
	f, ctx := newRoomFixture(t), context.Background()
	session := f.session("", f.anna, f.boris)
	chat, gone := f.group(session, f.anna, f.boris), f.group(session, f.anna, f.boris)

	sent, unsent := f.upload(chat, "sent", "a", f.anna), f.upload(chat, "unsent", "a", f.anna)
	orphan := f.upload(gone, "orphan", "a", f.anna)
	_, err := f.sendFiles(chat, "", f.anna, sent.ID)
	require.NoError(t, err)
	_, err = f.sendFiles(gone, "", f.anna, orphan.ID)
	require.NoError(t, err)
	_, err = f.db.Exec(ctx, "DELETE FROM chats WHERE id = $1", gone)
	require.NoError(t, err)
	_, err = f.files.Save("not-ours.txt", strings.NewReader("a"))
	require.NoError(t, err)

	deleted, err := f.chats.DeleteAbandonedFiles(ctx, time.Now().Add(-time.Hour))
	require.NoError(t, err)
	assert.Zero(t, deleted, "too recent")
	assert.True(t, f.stored(unsent.ID))

	deleted, err = f.chats.DeleteAbandonedFiles(ctx, time.Now().Add(time.Hour))
	require.NoError(t, err)
	assert.Equal(t, 2, deleted)
	assert.True(t, f.stored(sent.ID))
	assert.True(t, f.stored("not-ours.txt"))
	assert.False(t, f.stored(unsent.ID))
	assert.False(t, f.stored(orphan.ID))
	_, err = f.sendFiles(chat, "", f.anna, unsent.ID)
	assert.ErrorIs(t, err, ErrInvalidData)
	assert.NoError(t, f.open(chat, sent.ID, f.boris))
}

func TestFilesSummary(t *testing.T) {
	f, ctx := newRoomFixture(t), context.Background()
	session := f.session("", f.anna, f.boris)
	chat := f.group(session, f.anna, f.boris)

	for _, tc := range []struct {
		names []string
		want  *dtos.AttachmentSummary
	}{
		{nil, nil},
		{[]string{"map.png"}, &dtos.AttachmentSummary{Count: 1, Kind: "image", FileName: "map.png"}},
		{[]string{"a.png", "b.jpg"}, &dtos.AttachmentSummary{Count: 2, Kind: "image"}},
		{[]string{"a.png", "b.mp3"}, &dtos.AttachmentSummary{Count: 2, Kind: "file"}},
		{[]string{"rules.pdf"}, &dtos.AttachmentSummary{Count: 1, Kind: "file", FileName: "rules.pdf"}},
	} {
		var ids []string
		for _, name := range tc.names {
			ids = append(ids, f.upload(chat, name, "a", f.anna).ID)
		}
		msg, err := f.sendFiles(chat, "text", f.anna, ids...)
		require.NoError(t, err)
		assert.Equal(t, tc.want, dtos.SummarizeAttachments(msg.Attachments), tc.names)

		chats, err := f.chats.ListForSession(ctx, session, f.boris)
		require.NoError(t, err)
		found := false
		for _, c := range chats.Chats {
			if c.ID == chat {
				found = true
				assert.Equal(t, tc.want, c.LastMessage.Attachments, tc.names)
			}
		}
		assert.True(t, found)

		reply, err := f.chats.SendMessage(ctx, SendMessageInput{ChatID: chat, Body: "reply", ReplyToID: &msg.ID}, f.boris)
		require.NoError(t, err)
		assert.Equal(t, tc.want, reply.ReplyTo.Attachments, tc.names)
		single, err := f.chats.GetMessageById(ctx, chat, reply.ID, f.anna)
		require.NoError(t, err)
		assert.Equal(t, tc.want, single.ReplyTo.Attachments, tc.names)
		page, err := f.chats.ListMessages(ctx, &ListMessagesInput{ChatID: chat}, f.anna)
		require.NoError(t, err)
		assert.Equal(t, tc.want, page.Messages[0].ReplyTo.Attachments, tc.names)
	}
}
