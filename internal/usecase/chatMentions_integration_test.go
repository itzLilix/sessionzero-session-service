package usecase

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/itzLilix/sessionzero-session-service/internal/entities"
	"github.com/itzLilix/sessionzero-shared/dtos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// directory is a profile service whose users can change their usernames.
type directory struct {
	ProfileClient
	names map[string]string // by id
	down  bool
}

func (d *directory) find(match func(id, name string) bool) (map[string]dtos.UserBrief, error) {
	if d.down {
		return nil, errors.New("profile service is down")
	}
	out := map[string]dtos.UserBrief{}
	for id, name := range d.names {
		if match(id, name) {
			out[id] = dtos.UserBrief{ID: id, Username: name}
		}
	}
	return out, nil
}

func (d *directory) GetBriefs(_ context.Context, ids []string) (map[string]dtos.UserBrief, error) {
	return d.find(func(id, _ string) bool { return contains(ids, id) })
}

func (d *directory) GetBriefsByUsernames(_ context.Context, names []string) (map[string]dtos.UserBrief, error) {
	return d.find(func(_, name string) bool { return contains(names, strings.ToLower(name)) })
}

func contains(items []string, item string) bool {
	for _, i := range items {
		if i == item {
			return true
		}
	}
	return false
}

func TestMentions(t *testing.T) {
	f, ctx := newRoomFixture(t), context.Background()
	anna, boris, vera := f.anna.UserID, f.boris.UserID, f.vera.UserID
	people := &directory{names: map[string]string{anna: "Anna", boris: "boris", vera: "vera"}}
	f.chats.profile = people
	session := f.session("", f.anna, f.boris)
	chat := f.group(session, f.anna, f.boris)

	say := func(body string, replyTo *string) *dtos.MessagePayload {
		t.Helper()
		msg, err := f.chats.SendMessage(ctx, SendMessageInput{ChatID: chat, Body: body, ReplyToID: replyTo}, f.boris)
		require.NoError(t, err)
		return msg
	}
	read := func(id string) *dtos.MessagePayload {
		t.Helper()
		msg, err := f.chats.GetMessageById(ctx, chat, id, f.anna)
		require.NoError(t, err)
		return msg
	}
	stored := func(id string) []string {
		t.Helper()
		var ids []string
		require.NoError(t, f.db.QueryRow(ctx,
			"SELECT COALESCE(array_agg(mentioned_user_id::text ORDER BY mentioned_user_id::text), '{}') FROM message_mentions WHERE message_id = $1", id).Scan(&ids))
		return ids
	}

	// Vera is not in the chat, nobody is not anywhere.
	msg := say("@anna, @vera. @nobody @all", nil)
	body := "<@" + anna + ">, <@" + vera + ">. @nobody <@all>"
	assert.Equal(t, body, msg.Body)
	named := []dtos.MentionedUser{{ID: anna, Username: "Anna"}, {ID: vera, Username: "vera"}}
	assert.Equal(t, named, msg.Mentions)
	assert.ElementsMatch(t, []string{anna, vera}, stored(msg.ID))

	// Anna changes the username and Boris takes the old one.
	people.names[anna], people.names[boris] = "queen", "anna"
	named[0].Username = "queen"
	got := read(msg.ID)
	assert.Equal(t, body, got.Body)
	assert.Equal(t, named, got.Mentions)

	page, err := f.chats.ListMessages(ctx, &ListMessagesInput{ChatID: chat}, f.anna)
	require.NoError(t, err)
	assert.Equal(t, named, page.Messages[0].Mentions)

	const text = "@queen, @vera. @nobody @all"
	list, err := f.chats.ListForSession(ctx, session, f.anna)
	require.NoError(t, err)
	var last string
	for _, c := range list.Chats {
		if c.ID == chat {
			last = *c.LastMessage.Body
		}
	}
	assert.Equal(t, text, last)

	reply := say("ok", &msg.ID)
	assert.Equal(t, text, reply.ReplyTo.ContentPreview)
	assert.Equal(t, text, read(reply.ID).ReplyTo.ContentPreview)

	// Editing replaces the mentions.
	edited, err := f.chats.EditMessage(ctx, EditMessageInput{ChatID: chat, MessageID: msg.ID, Body: "@anna"}, f.boris)
	require.NoError(t, err)
	assert.Equal(t, "<@"+boris+">", edited.Body)
	assert.Equal(t, []dtos.MentionedUser{{ID: boris, Username: "anna"}}, edited.Mentions)
	assert.Equal(t, []string{boris}, stored(msg.ID))

	// Messages go through without the profile service.
	people.down = true
	assert.Equal(t, "@queen <@all>", say("@queen @all", nil).Body)
	got = read(msg.ID)
	assert.Equal(t, "<@"+boris+">", got.Body)
	assert.Empty(t, got.Mentions)
}

func TestChatMembersAreForThoseInTheChat(t *testing.T) {
	f, ctx := newRoomFixture(t), context.Background()
	chat := f.group(f.session("", f.anna, f.boris, f.vera), f.anna, f.boris)

	members, err := f.chats.ListMembers(ctx, chat, f.boris)
	require.NoError(t, err)
	var ids []string
	for _, m := range members {
		ids = append(ids, m.UserID)
	}
	assert.ElementsMatch(t, []string{f.anna.UserID, f.boris.UserID}, ids)

	_, err = f.chats.ListMembers(ctx, chat, f.vera)
	assert.ErrorIs(t, err, ErrForbidden)
	_, err = f.chats.ListMembers(ctx, chat, &entities.Viewer{})
	assert.ErrorIs(t, err, ErrUnauthorized)
}
