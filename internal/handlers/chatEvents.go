package handlers

import (
	"github.com/gofiber/fiber/v3"
	"github.com/itzLilix/sessionzero-session-service/internal/handlers/chatws"
	"github.com/rs/zerolog"
)

// roomAudience returns everyone in the session's room, that is, its campaign if
// it is tied. Live updates are best-effort, so a failure is only logged.
func roomAudience(c fiber.Ctx, chats ChatUsecase, log zerolog.Logger, sessionID string) []string {
	users, err := chats.ListRoomAudience(c.Context(), sessionID)
	if err != nil {
		log.Warn().Err(err).Str("sessionId", sessionID).Msg("chat audience not loaded")
	}
	return users
}

// notifyChatsChanged has the users reload their chat lists.
func notifyChatsChanged(conns ChatConnections, users []string) {
	conns.NotifyUsers(users, "", chatws.EventChatsChanged, nil)
}
