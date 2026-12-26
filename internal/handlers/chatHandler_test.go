package handlers

import (
	"context"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/itzLilix/sessionzero-session-service/internal/entities"
	"github.com/itzLilix/sessionzero-session-service/internal/handlers/chatws"
	uc "github.com/itzLilix/sessionzero-session-service/internal/usecase"
	"github.com/itzLilix/sessionzero-shared/dtos"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// savedBefore treats every message as repeated; other ChatUsecase calls, such
// as looking up whom to notify, would panic.
type savedBefore struct{ ChatUsecase }

func (savedBefore) SendMessage(_ context.Context, in uc.SendMessageInput, _ *entities.Viewer) (*dtos.MessagePayload, error) {
	return &dtos.MessagePayload{ID: "saved", ClientNonce: in.ClientNonce, Repeated: true}, nil
}

func TestSendMessage_RepeatedNotAnnounced(t *testing.T) {
	h := &chatHandler{uc: savedBefore{}, log: zerolog.Nop(), hub: chatws.NewHub(zerolog.Nop())}
	app := fiber.New()
	app.Post("/chats/:chatId/messages", h.sendMessage)

	req := httptest.NewRequest("POST", "/chats/c/messages", strings.NewReader(`{"body":"hi","clientNonce":"n"}`))
	req.Header.Set("Content-Type", "application/json")
	res, err := app.Test(req)
	require.NoError(t, err)
	body, err := io.ReadAll(res.Body)
	require.NoError(t, err)

	assert.Equal(t, fiber.StatusOK, res.StatusCode)
	assert.Contains(t, string(body), `"id":"saved"`)
	assert.Contains(t, string(body), `"clientNonce":"n"`)
	assert.NotContains(t, strings.ToLower(string(body)), "repeated")
}
