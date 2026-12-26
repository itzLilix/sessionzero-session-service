package chatws

import (
	"context"
	"testing"

	"github.com/itzLilix/sessionzero-session-service/internal/entities"
	"github.com/itzLilix/sessionzero-session-service/internal/usecase"
	"github.com/itzLilix/sessionzero-shared/dtos"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
)

// savedBefore treats every message as repeated; other Usecase calls, such as
// looking up whom to notify, would panic.
type savedBefore struct{ Usecase }

func (savedBefore) SendMessage(_ context.Context, in usecase.SendMessageInput, _ *entities.Viewer) (*dtos.MessagePayload, error) {
	return &dtos.MessagePayload{ID: "saved", ClientNonce: in.ClientNonce, Repeated: true}, nil
}

func TestRepeatedMessageConfirmedToSenderOnly(t *testing.T) {
	hub := NewHub(zerolog.Nop())
	go hub.Run()
	connect := func(userID string) *Client {
		c := &Client{hub: hub, uc: savedBefore{}, ctx: context.Background(), send: make(chan []byte, 2), ChatID: "chat", viewer: &entities.Viewer{UserID: userID}}
		hub.register <- c
		return c
	}
	sender, other := connect("anna"), connect("boris")

	sender.handleMessage(IncomingMessage{Type: EventMessage, Body: "hi", ClientNonce: "n"})
	hub.Publish("chat", []byte("next"))

	confirmation := string(<-sender.send)
	assert.Contains(t, confirmation, `"id":"saved"`)
	assert.Contains(t, confirmation, `"clientNonce":"n"`)
	assert.Equal(t, "next", string(<-other.send))
}
