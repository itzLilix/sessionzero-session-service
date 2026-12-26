package usecase

import (
	"context"
	"errors"

	"github.com/itzLilix/sessionzero-session-service/internal/infrastructure"
	"github.com/itzLilix/sessionzero-shared/dtos"
	"github.com/rs/zerolog/log"
)

// ChatAnnouncer shows a new message to those who are online.
type ChatAnnouncer interface {
	AnnounceMessage(chatID string, memberIDs []string, msg *dtos.MessagePayload)
}

// ChatEvents writes messages from the system into chats.
type ChatEvents struct {
	repo      ChatRepository
	profile   ProfileClient
	announcer ChatAnnouncer
}

func NewChatEvents(repo ChatRepository, profile ProfileClient, announcer ChatAnnouncer) *ChatEvents {
	return &ChatEvents{repo: repo, profile: profile, announcer: announcer}
}

// eventLog collects the events of one operation. They are saved in its
// transaction, and announced once that is committed.
type eventLog struct {
	*ChatEvents
	saved []savedEvent
}

type savedEvent struct {
	chatID string
	msg    *dtos.MessagePayload
}

func (e *ChatEvents) begin() *eventLog { return &eventLog{ChatEvents: e} }

// inGeneral saves the event in the general chat in effect for the session.
func (l *eventLog) inGeneral(ctx context.Context, sessionID string, event dtos.ChatEvent) error {
	chatID, title, err := l.repo.GetGeneralChat(ctx, sessionID)
	if errors.Is(err, infrastructure.ErrNotFound) {
		log.Warn().Str("session_id", sessionID).Msg("no general chat for an event")
		return nil
	}
	if err != nil {
		return err
	}
	event.SessionTitle = title
	return l.inChat(ctx, chatID, event)
}

func (l *eventLog) inChat(ctx context.Context, chatID string, event dtos.ChatEvent) error {
	msg, err := l.repo.SaveEvent(ctx, chatID, &event)
	if err != nil {
		return err
	}
	l.saved = append(l.saved, savedEvent{chatID, msg})
	return nil
}

// departures tells the groups who is no longer in them.
func (l *eventLog) departures(ctx context.Context, left []infrastructure.GroupDeparture) error {
	for _, d := range left {
		if err := l.inChat(ctx, d.ChatID, dtos.ChatEvent{Type: dtos.EventMemberLeft, UserIDs: d.UserIDs}); err != nil {
			return err
		}
	}
	return nil
}

// announce is best effort: the events are in the history anyway.
func (l *eventLog) announce(ctx context.Context) {
	if len(l.saved) == 0 {
		return
	}
	var ids []string
	for _, s := range l.saved {
		ids = append(ids, s.msg.Event.Involved()...)
	}
	users := map[string]dtos.UserBrief{}
	if len(ids) > 0 {
		found, err := l.profile.GetBriefs(ctx, ids)
		if err != nil {
			log.Error().Err(err).Msg("users of chat events not named")
		}
		users = found
	}
	for _, s := range l.saved {
		nameEvent(s.msg.Event, users)
		members, err := l.repo.ListMemberIDs(ctx, s.chatID)
		if err != nil {
			log.Error().Err(err).Str("chat_id", s.chatID).Msg("chat event not sent to chat lists")
		}
		l.announcer.AnnounceMessage(s.chatID, members, s.msg)
	}
}

func nameEvent(event *dtos.ChatEvent, users map[string]dtos.UserBrief) {
	for _, id := range event.Involved() {
		user, ok := users[id]
		if !ok {
			continue
		}
		if event.Users == nil {
			event.Users = map[string]dtos.UserBrief{}
		}
		event.Users[id] = user
	}
}

// statusEvent tells what a change of status means to the players, if anything:
// they don't know about drafts.
func statusEvent(s *dtos.Session, to dtos.SessionStatus) (dtos.ChatEventType, bool) {
	if s.Status == dtos.Draft {
		return dtos.EventSessionTied, to == dtos.Published && s.Type == dtos.CampaignType
	}
	switch to {
	case dtos.Published:
		return dtos.EventSessionReopened, true
	case dtos.Ongoing:
		return dtos.EventSessionStarted, true
	case dtos.Completed:
		return dtos.EventSessionCompleted, true
	case dtos.Cancelled:
		return dtos.EventSessionCancelled, true
	}
	return "", false
}

// editEvents tells what the players need to know about an edited session.
func editEvents(before, after *dtos.Session) []dtos.ChatEvent {
	if before.Status == dtos.Draft {
		return nil
	}
	var events []dtos.ChatEvent
	from, to := before.ScheduledAt, after.ScheduledAt
	if to != nil && (from == nil || !from.Equal(*to)) {
		events = append(events, dtos.ChatEvent{Type: dtos.EventSessionRescheduled, From: from, To: to})
	}

	address := func(s *dtos.Session) string {
		if s.Format != dtos.Offline || s.Location == nil {
			return ""
		}
		return s.Location.Address
	}
	if before.Format != after.Format || address(before) != address(after) {
		events = append(events, dtos.ChatEvent{
			Type: dtos.EventSessionRelocated, Format: after.Format, Address: address(after),
		})
	}
	return events
}
