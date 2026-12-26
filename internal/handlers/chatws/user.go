package chatws

import (
	"context"

	"github.com/gofiber/contrib/v3/websocket"
	"github.com/itzLilix/sessionzero-session-service/internal/entities"
	"github.com/itzLilix/sessionzero-session-service/internal/mentions"
	"github.com/itzLilix/sessionzero-shared/dtos"
)

// Besides the chat it has open, a client keeps one personal connection that
// hears about all of the user's chats. It only listens: whatever the client
// sends is dropped.
//
//	EventActivity     -> dtos.ChatActivityPayload, or null if the last message
//	                     may have been edited or deleted
//	EventChatsChanged -> null; the set of chats or their members changed

func userRoom(userID string) string { return "user:" + userID }

// ServeUser runs a personal connection for its lifetime.
func ServeUser(hub *Hub, conn *websocket.Conn, viewer *entities.Viewer) {
	ctx, cancel := context.WithCancel(context.Background())
	c := &Client{
		hub:      hub,
		conn:     conn,
		send:     make(chan []byte, 32),
		ChatID:   userRoom(viewer.UserID),
		viewer:   viewer,
		personal: true,
		ctx:      ctx,
		cancel:   cancel,
	}
	hub.register <- c
	go c.writePump()
	c.readPump()
}

// NotifyUsers sends an event about a chat to the users' personal connections.
func (h *Hub) NotifyUsers(userIDs []string, chatID string, eventType Event, payload any) {
	msg, err := MarshalEvent(chatID, eventType, payload)
	if err != nil {
		h.log.Error().Err(err).Str("chat_id", chatID).Msg("chatws: failed to marshal user event")
		return
	}
	for _, id := range userIDs {
		h.Publish(userRoom(id), msg)
	}
}

// Audience tells who can see a chat.
type Audience interface {
	ListChatAudience(ctx context.Context, chatID string) ([]string, error)
}

// NotifyActivity tells the chat's members about its new last message, or, when
// msg is nil, that they should look it up again.
func (h *Hub) NotifyActivity(ctx context.Context, uc Audience, chatID string, msg *dtos.MessagePayload) {
	members, err := uc.ListChatAudience(ctx, chatID)
	if err != nil {
		h.log.Error().Err(err).Str("chat_id", chatID).Msg("chatws: activity not sent")
		return
	}
	h.notifyActivity(members, chatID, msg)
}

// AnnounceMessage sends out a message that didn't come from a client.
func (h *Hub) AnnounceMessage(chatID string, memberIDs []string, msg *dtos.MessagePayload) {
	_ = h.PublishEvent(chatID, EventMessage, msg) // logs its error
	h.notifyActivity(memberIDs, chatID, msg)
}

func (h *Hub) notifyActivity(members []string, chatID string, msg *dtos.MessagePayload) {
	var payload *dtos.ChatActivityPayload
	if msg != nil {
		body := mentions.Plain(msg.Body, mentions.Names(msg.Mentions))
		payload = &dtos.ChatActivityPayload{
			LastMessage: dtos.ChatLastMessage{
				SenderID:    msg.SenderID,
				Body:        &body,
				Attachments: dtos.SummarizeAttachments(msg.Attachments),
				Roll:        msg.Roll.Summary(),
				Event:       msg.Event,
			},
			LastMessageAt: msg.CreatedAt,
		}
	}
	h.NotifyUsers(members, chatID, EventActivity, payload)
}
