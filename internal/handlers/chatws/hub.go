package chatws

import (
	"context"

	"github.com/gofiber/contrib/v3/websocket"
	"github.com/rs/zerolog"
)

// CloseAccessRevoked tells the client it may not reconnect to this chat. The
// frontend matches on the number (chatsTab/socket.ts).
const CloseAccessRevoked = 4403

// Hub keeps track of connected clients grouped by chat room (chatID) and
// fans out messages to every client in a room. One Hub per process; start
// it once with `go hub.Run()` at boot.
type Hub struct {
	rooms map[string]map[*Client]bool // chatID -> set of clients

	register   chan *Client
	unregister chan *Client
	broadcast  chan *RoomMessage
	revoke     chan *Client
	snapshot   chan chan []*Client

	log zerolog.Logger
}

// RoomMessage is an outbound payload destined for every client in a room.
type RoomMessage struct {
	ChatID  string
	Payload []byte // pre-marshaled JSON
	only    *Client // if set, nobody else in the room gets it
}

func NewHub(log zerolog.Logger) *Hub {
	return &Hub{
		rooms:      make(map[string]map[*Client]bool),
		register:   make(chan *Client),
		unregister: make(chan *Client),
		broadcast:  make(chan *RoomMessage, 256),
		revoke:     make(chan *Client),
		snapshot:   make(chan chan []*Client),
		log:        log,
	}
}

// Run owns all room state, so every mutation goes through its channels —
// no mutex needed as long as nothing else touches h.rooms directly.
func (h *Hub) Run() {
	for {
		select {
		case c := <-h.register:
			if h.rooms[c.ChatID] == nil {
				h.rooms[c.ChatID] = make(map[*Client]bool)
			}
			h.rooms[c.ChatID][c] = true

		case c := <-h.unregister:
			h.remove(c, nil)

		case c := <-h.revoke:
			h.remove(c, websocket.FormatCloseMessage(CloseAccessRevoked, "access revoked"))

		case reply := <-h.snapshot:
			var all []*Client
			for _, clients := range h.rooms {
				for c := range clients {
					all = append(all, c)
				}
			}
			reply <- all

		case m := <-h.broadcast:
			for c := range h.rooms[m.ChatID] {
				if m.only != nil && c != m.only {
					continue
				}
				select {
				case c.send <- m.Payload:
				default:
					// Slow consumer: don't let one stuck client block the
					// whole room's broadcast. Drop it; readPump/writePump
					// will notice the closed channel and clean up.
					h.log.Warn().Str("user_id", c.viewer.UserID).Str("chat_id", c.ChatID).Msg("chatws: dropping slow client")
					go func(c *Client) { h.unregister <- c }(c)
				}
			}
		}
	}
}

// remove drops the client from its room, once. closeMessage is what writePump
// says goodbye with; closing send is what publishes it to that goroutine.
func (h *Hub) remove(c *Client, closeMessage []byte) {
	clients := h.rooms[c.ChatID]
	if !clients[c] {
		return
	}
	delete(clients, c)
	c.closeMessage = closeMessage
	close(c.send)
	if len(clients) == 0 {
		delete(h.rooms, c.ChatID)
	}
}

// DropRevoked disconnects everyone who can no longer read the chat they are
// connected to; access is otherwise only checked on connect. Call it after a
// change that can take access away. The checks run on the caller's goroutine so
// that a slow database doesn't stall broadcasts.
func (h *Hub) DropRevoked(ctx context.Context) {
	reply := make(chan []*Client, 1)
	h.snapshot <- reply
	for _, c := range <-reply {
		if c.personal {
			continue
		}
		allowed, err := c.uc.CanAccessChat(ctx, c.ChatID, c.viewer)
		if err != nil {
			h.log.Error().Err(err).Str("user_id", c.viewer.UserID).Str("chat_id", c.ChatID).Msg("chatws: access recheck failed")
			continue
		}
		if !allowed {
			h.revoke <- c
		}
	}
}

// Publish lets code outside this package (e.g. a REST endpoint that also
// writes chat messages, or a system/event message) push into a room
// without reaching into the channel directly.
func (h *Hub) Publish(chatID string, payload []byte) {
	h.broadcast <- &RoomMessage{ChatID: chatID, Payload: payload}
}

// publishTo sends an event to one client. Going through the hub, unlike
// Client.sendDirect, it is safe at any time: the hub is what closes send.
func (h *Hub) publishTo(c *Client, eventType Event, payload any) error {
	full, err := MarshalEvent(c.ChatID, eventType, payload)
	if err != nil {
		return err
	}
	h.broadcast <- &RoomMessage{ChatID: c.ChatID, Payload: full, only: c}
	return nil
}

// PublishEvent is the one-call version of Publish for REST handlers: it
// wraps payload in the OutgoingEvent envelope and publishes it. This is
// what a mutating REST endpoint should call right after its usecase call
// succeeds — call it once per request, and only from the transport layer
// that received the request, never from inside the usecase itself (a
// websocket-originated change already broadcasts via Client, so if the
// usecase also published, it would double-broadcast for that path).
func (h *Hub) PublishEvent(chatID string, eventType Event, payload any) error {
	full, err := MarshalEvent(chatID, eventType, payload)
	if err != nil {
		h.log.Error().Err(err).Str("chat_id", chatID).Msg("chatws: failed to marshal event")
		return err
	}
	h.Publish(chatID, full)
	return nil
}