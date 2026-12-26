package usecase

import (
	"context"
	"fmt"
	"strings"

	"github.com/itzLilix/sessionzero-session-service/internal/entities"
	"github.com/itzLilix/sessionzero-session-service/internal/mentions"
	"github.com/itzLilix/sessionzero-shared/dtos"
	"github.com/rs/zerolog/log"
)

// ListMembers returns the members of the chat to those who can read it.
func (uc *chatUsecase) ListMembers(ctx context.Context, chatID string, v *entities.Viewer) ([]dtos.ChatMember, error) {
	if !v.IsAuthenticated() {
		return nil, ErrUnauthorized
	}
	allowed, err := uc.CanAccessChat(ctx, chatID, v)
	if err != nil {
		return nil, fmt.Errorf("check chat access: %w", err)
	}
	if !allowed {
		return nil, ErrForbidden
	}
	members, err := uc.chatRepo.ListChatMembers(ctx, chatID)
	if err != nil {
		return nil, mapRepoErr("list chat members", err)
	}
	if members == nil {
		members = []dtos.ChatMember{}
	}
	return members, nil
}

// encodeMentions makes the @usernames in a text refer to their users. If they
// can't be looked up, the message still matters more than its mentions.
func (uc *chatUsecase) encodeMentions(ctx context.Context, text string) string {
	ids := map[string]string{}
	if names := mentions.Usernames(text); len(names) > 0 {
		users, err := uc.profile.GetBriefsByUsernames(ctx, names)
		if err != nil {
			log.Error().Err(err).Msg("mentioned users not looked up; left as text")
		}
		for id, u := range users {
			ids[strings.ToLower(u.Username)] = id
		}
	}
	return mentions.Encode(text, ids)
}

// nameUsers fills in the current names of those mentioned in the messages, or
// involved in their events, and in what they reply to.
func (uc *chatUsecase) nameUsers(ctx context.Context, messages ...*dtos.MessagePayload) {
	var ids []string
	for _, m := range messages {
		ids = append(ids, mentions.UserIDs(m.Body)...)
		ids = append(ids, m.Event.Involved()...)
		if m.ReplyTo != nil {
			ids = append(ids, m.ReplyTo.Event.Involved()...)
			ids = append(ids, mentions.UserIDs(m.ReplyTo.ContentPreview)...)
		}
	}
	var users map[string]dtos.UserBrief
	if len(ids) > 0 {
		var err error
		users, err = uc.profile.GetBriefs(ctx, ids)
		if err != nil {
			log.Error().Err(err).Msg("users in messages not named")
		}
	}
	names := usernames(users)
	for _, m := range messages {
		nameEvent(m.Event, users)
		for _, id := range mentions.UserIDs(m.Body) {
			if name, ok := names[id]; ok {
				m.Mentions = append(m.Mentions, dtos.MentionedUser{ID: id, Username: name})
			}
		}
		if m.ReplyTo != nil {
			nameEvent(m.ReplyTo.Event, users)
			m.ReplyTo.ContentPreview = mentions.Plain(m.ReplyTo.ContentPreview, names)
		}
	}
}

func usernames(users map[string]dtos.UserBrief) map[string]string {
	names := make(map[string]string, len(users))
	for id, u := range users {
		names[id] = u.Username
	}
	return names
}

func pointers[T any](items []T) []*T {
	out := make([]*T, len(items))
	for i := range items {
		out[i] = &items[i]
	}
	return out
}
