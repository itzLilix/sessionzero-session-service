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
