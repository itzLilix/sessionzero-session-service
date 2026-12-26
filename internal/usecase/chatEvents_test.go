package usecase

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/itzLilix/sessionzero-session-service/internal/entities"
	"github.com/itzLilix/sessionzero-session-service/internal/infrastructure"
	"github.com/itzLilix/sessionzero-shared/dtos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type announcement struct {
	chatID  string
	members []string
	msg     *dtos.MessagePayload
}

type fakeAnnouncer struct{ sent []announcement }

func (a *fakeAnnouncer) AnnounceMessage(chatID string, memberIDs []string, msg *dtos.MessagePayload) {
	a.sent = append(a.sent, announcement{chatID, memberIDs, msg})
}

func TestEditEvents(t *testing.T) {
	date := time.Now().Add(time.Hour)
	later := date.Add(time.Hour)
	at := func(address string) *dtos.Location { return &dtos.Location{Address: address} }
	online := dtos.Session{Status: dtos.Published, Format: dtos.Online, ScheduledAt: &date}
	offline := dtos.Session{Status: dtos.Published, Format: dtos.Offline, ScheduledAt: &date, Location: at("A")}

	retitled := online
	retitled.Title = "New"
	assert.Empty(t, editEvents(&online, &retitled))

	staleAddress := online
	staleAddress.Location = at("B")
	assert.Empty(t, editEvents(&online, &staleAddress), "the address of an online session means nothing")

	moved := offline
	moved.Location, moved.ScheduledAt = at("B"), &later
	assert.Equal(t, []dtos.ChatEvent{
		{Type: dtos.EventSessionRescheduled, From: &date, To: &later},
		{Type: dtos.EventSessionRelocated, Format: dtos.Offline, Address: "B"},
	}, editEvents(&offline, &moved))
	assert.Equal(t, []dtos.ChatEvent{{Type: dtos.EventSessionRelocated, Format: dtos.Online}}, editEvents(&offline, &online))

	draft := offline
	draft.Status = dtos.Draft
	assert.Empty(t, editEvents(&draft, &moved))
}

// events returns the types of the events in the chat, oldest first.
func (f *roomFixture) events(chatID string) []dtos.ChatEventType {
	f.t.Helper()
	messages, err := f.repo.ListMessages(context.Background(), &infrastructure.ListMessagesParams{ChatID: chatID, Limit: 50})
	require.NoError(f.t, err)
	types := []dtos.ChatEventType{}
	for _, m := range slices.Backward(messages) {
		if m.Event != nil {
			assert.Empty(f.t, m.SenderID)
			types = append(types, m.Event.Type)
		}
	}
	return types
}

func (f *roomFixture) general(sessionID string) string {
	f.t.Helper()
	id, _, err := f.repo.GetGeneralChat(context.Background(), sessionID)
	require.NoError(f.t, err)
	return id
}

func (f *roomFixture) status(sessionID string, status dtos.SessionStatus) {
	f.t.Helper()
	_, err := f.sessions.ChangeStatus(context.Background(), sessionID, f.master, status)
	require.NoError(f.t, err)
}

func TestSessionEvents(t *testing.T) {
	f := newRoomFixture(t)
	ctx := context.Background()
	s := f.session("", f.anna)
	chat := f.general(s)

	require.NoError(t, f.sessions.Join(ctx, s, f.anna), "again")
	date := time.Now().Add(48 * time.Hour)
	for range 2 { // the second edit changes nothing
		_, err := f.sessions.Edit(ctx, s, f.master, SessionInput{ScheduledAt: &date})
		require.NoError(t, err)
	}
	title := "Other"
	_, err := f.sessions.Edit(ctx, s, f.master, SessionInput{Title: &title})
	require.NoError(t, err)
	f.status(s, dtos.Cancelled)
	f.status(s, dtos.Published)
	f.status(s, dtos.Ongoing)
	f.status(s, dtos.Completed)

	want := []dtos.ChatEventType{
		dtos.EventPlayerJoined, dtos.EventSessionRescheduled, dtos.EventSessionCancelled,
		dtos.EventSessionReopened, dtos.EventSessionStarted, dtos.EventSessionCompleted,
	}
	assert.Equal(t, want, f.events(chat))

	require.Len(t, f.announced.sent, len(want))
	for i, a := range f.announced.sent {
		assert.Equal(t, chat, a.chatID)
		assert.Equal(t, want[i], a.msg.Event.Type)
		assert.Empty(t, a.msg.Event.SessionTitle, "the chat is the session's own")
		assert.ElementsMatch(t, []string{f.master.UserID, f.anna.UserID}, a.members)
	}

	page, err := f.chats.ListForSession(ctx, s, f.anna)
	require.NoError(t, err)
	require.NotNil(t, page.Chats[0].LastMessage)
	assert.Equal(t, dtos.EventSessionCompleted, page.Chats[0].LastMessage.Event.Type)
}

func TestCampaignEventsNameTheSession(t *testing.T) {
	f := newRoomFixture(t)
	c := f.campaign()
	first, second := f.session(c, f.anna), f.session("", f.boris)
	chat := f.general(first)
	group := f.group(first, f.master, f.anna)

	f.tie(c, second, true)
	f.untie(c, second)
	assert.Equal(t, []dtos.ChatEventType{
		dtos.EventSessionTied, dtos.EventPlayerJoined, dtos.EventSessionTied, dtos.EventSessionUntied,
	}, f.events(chat))
	assert.Equal(t, []dtos.ChatEventType{dtos.EventPlayerJoined}, f.events(f.general(second)))
	for _, a := range f.announced.sent {
		if a.chatID == chat {
			assert.Equal(t, "Room test", a.msg.Event.SessionTitle)
		}
	}

	// Anna leaves the campaign together with her only session.
	require.NoError(t, f.sessions.Delete(context.Background(), first, f.master))
	events := f.events(chat)
	assert.Equal(t, dtos.EventSessionUntied, events[len(events)-1])
	assert.Equal(t, []dtos.ChatEventType{dtos.EventGroupCreated, dtos.EventMemberLeft}, f.events(group))
}

func TestEventsCanBeAnsweredAndPinnedButNotChanged(t *testing.T) {
	f := newRoomFixture(t)
	ctx := context.Background()
	s := f.session("", f.anna)
	chat := f.general(s)
	event := f.announced.sent[0].msg.ID

	sent, err := f.chats.SendMessage(ctx, SendMessageInput{ChatID: chat, Body: "hi", ReplyToID: &event}, f.anna)
	require.NoError(t, err)
	assert.Equal(t, dtos.EventPlayerJoined, sent.ReplyTo.Event.Type)
	_, err = f.chats.SetPinned(ctx, chat, event, true, f.master)
	require.NoError(t, err)
	pins, err := f.repo.ListPinned(ctx, chat)
	require.NoError(t, err)
	require.Len(t, pins, 1)

	for _, v := range []*entities.Viewer{f.master, f.anna} {
		_, err = f.chats.EditMessage(ctx, EditMessageInput{ChatID: chat, MessageID: event, Body: "x"}, v)
		assert.ErrorIs(t, err, ErrForbidden)
		assert.ErrorIs(t, f.chats.DeleteMessage(ctx, chat, event, v), ErrForbidden)
	}
}
