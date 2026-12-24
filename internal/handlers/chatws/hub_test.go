package chatws

import (
	"context"
	"testing"

	"github.com/itzLilix/sessionzero-session-service/internal/entities"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
)

// accessList allows exactly the listed users; other Usecase calls would panic.
type accessList struct {
	Usecase
	allowed map[string]bool
}

func (a accessList) CanAccessChat(_ context.Context, _ string, v *entities.Viewer) (bool, error) {
	return a.allowed[v.UserID], nil
}

func TestDropRevoked(t *testing.T) {
	hub := NewHub(zerolog.Nop())
	go hub.Run()
	uc := accessList{allowed: map[string]bool{"stays": true}}
	connect := func(userID string) *Client {
		c := &Client{hub: hub, uc: uc, send: make(chan []byte, 1), ChatID: "chat", viewer: &entities.Viewer{UserID: userID}}
		hub.register <- c
		return c
	}
	stays, leaves := connect("stays"), connect("leaves")

	hub.DropRevoked(context.Background())
	hub.Publish("chat", []byte("hello"))

	assert.Equal(t, []byte("hello"), <-stays.send)
	msg, open := <-leaves.send
	assert.False(t, open, "got %q", msg)
	assert.NotEmpty(t, leaves.closeMessage)

	// readPump unregisters after the close; that must not close send twice.
	hub.unregister <- leaves
	hub.Publish("chat", []byte("again"))
	assert.Equal(t, []byte("again"), <-stays.send)
}

func TestNotifyUsers(t *testing.T) {
	hub := NewHub(zerolog.Nop())
	go hub.Run()
	connect := func(userID string) *Client {
		c := &Client{hub: hub, personal: true, send: make(chan []byte, 2), ChatID: userRoom(userID), viewer: &entities.Viewer{UserID: userID}}
		hub.register <- c
		return c
	}
	phone, laptop, stranger := connect("anna"), connect("anna"), connect("boris")

	hub.DropRevoked(context.Background()) // personal connections have no chat to lose
	hub.NotifyUsers([]string{"anna", "offline"}, "chat", EventChatsChanged, nil)
	hub.NotifyUsers([]string{"boris"}, "other", EventChatsChanged, nil)

	want := `{"type":"chats_changed","chatId":"chat","payload":null}`
	assert.JSONEq(t, want, string(<-phone.send))
	assert.JSONEq(t, want, string(<-laptop.send))
	assert.Contains(t, string(<-stranger.send), "other")
}
