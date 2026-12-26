package usecase

import (
	"context"
	"errors"
	"fmt"
	"mime/multipart"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/itzLilix/sessionzero-session-service/internal/entities"
	"github.com/itzLilix/sessionzero-session-service/internal/infrastructure"
	"github.com/itzLilix/sessionzero-shared/dtos"
	"github.com/itzLilix/sessionzero-shared/images"
	"github.com/itzLilix/sessionzero-shared/validation"
)

type CreateChatInput struct {
	SessionID string
	Kind      dtos.ChatKind
	// MemberIDs are the people besides the creator; exactly one for a direct chat.
	MemberIDs []string
	Title     string                // groups only
	Picture   *multipart.FileHeader // groups only, optional
}

// CreateChat makes a group or opens the direct chat with someone, returning the
// existing one if there is any. Everyone involved, the creator included, has to
// take part in the session or its campaign.
func (uc *chatUsecase) CreateChat(ctx context.Context, in CreateChatInput, v *entities.Viewer) (*dtos.ChatSummary, error) {
	if !v.IsAuthenticated() {
		return nil, ErrUnauthorized
	}
	memberIDs, err := validateCreateChat(&in, v)
	if err != nil {
		return nil, err
	}

	var chat *dtos.ChatSummary
	err = uc.txManager.WithTx(ctx, func(ctx context.Context) error {
		if err := uc.chatRepo.LockSession(ctx, in.SessionID); err != nil {
			return err
		}
		if err := uc.checkRoomUsers(ctx, in.SessionID, memberIDs, v); err != nil {
			return err
		}

		var chatID string
		if in.Kind == dtos.ChatDirectKind {
			chatID, err = uc.chatRepo.OpenDirectChat(ctx, in.SessionID, v.UserID, memberIDs[0])
		} else {
			chatID, err = uc.createGroup(ctx, &in, memberIDs, v)
		}
		if err != nil {
			return err
		}
		chat, err = uc.chatRepo.GetSessionChat(ctx, in.SessionID, chatID, v.UserID)
		return err
	})
	if err != nil {
		if errors.Is(err, ErrForbidden) || errors.Is(err, ErrInvalidData) ||
			errors.Is(err, ErrFileTooLarge) || errors.Is(err, ErrInvalidFileType) {
			return nil, err
		}
		return nil, mapRepoErr("create chat", err)
	}
	if last := chat.LastMessage; last != nil && last.Event != nil {
		uc.nameUsers(ctx, &dtos.MessagePayload{Event: last.Event})
	}
	return chat, nil
}

func (uc *chatUsecase) createGroup(ctx context.Context, in *CreateChatInput, memberIDs []string, v *entities.Viewer) (string, error) {
	var pictureURL *string
	if in.Picture != nil {
		url, err := uc.images.Upload(in.Picture, "chats")
		switch {
		case errors.Is(err, images.ErrFileTooLarge):
			return "", ErrFileTooLarge
		case errors.Is(err, images.ErrInvalidFileType):
			return "", ErrInvalidFileType
		case err != nil:
			return "", err
		}
		pictureURL = &url
	}
	chatID, err := uc.chatRepo.CreateGroupChat(ctx, &infrastructure.CreateGroupChatParams{
		SessionID:  in.SessionID,
		OwnerID:    v.UserID,
		MemberIDs:  memberIDs,
		Title:      in.Title,
		PictureURL: pictureURL,
	})
	if err != nil {
		return "", err
	}
	// Not announced: nobody has the chat yet.
	_, err = uc.chatRepo.SaveEvent(ctx, chatID, &dtos.ChatEvent{Type: dtos.EventGroupCreated, ActorID: v.UserID})
	return chatID, err
}

func (uc *chatUsecase) checkRoomUsers(ctx context.Context, sessionID string, memberIDs []string, v *entities.Viewer) error {
	roomUsers, err := uc.chatRepo.ListRoomUsers(ctx, sessionID)
	if err != nil {
		return err
	}
	// Admins too: they have no business in a chat of a game they don't play.
	if !slices.Contains(roomUsers, v.UserID) {
		return ErrForbidden
	}
	for _, id := range memberIDs {
		if !slices.Contains(roomUsers, id) {
			return invalidField("memberIds", validation.Unknown)
		}
	}
	return nil
}

// validateCreateChat trims the title and returns the members without duplicates
// and the creator.
func validateCreateChat(in *CreateChatInput, v *entities.Viewer) ([]string, error) {
	if _, err := uuid.Parse(in.SessionID); err != nil {
		return nil, ErrNotFound
	}

	var fields validation.Fields
	memberIDs := make([]string, 0, len(in.MemberIDs))
	for _, raw := range in.MemberIDs {
		parsed, err := uuid.Parse(raw)
		if err != nil {
			return nil, invalidField("memberIds", validation.InvalidValue)
		}
		id := parsed.String()
		if id != v.UserID && !slices.Contains(memberIDs, id) {
			memberIDs = append(memberIDs, id)
		}
	}
	if len(memberIDs) == 0 {
		fields.Add("memberIds", validation.Required)
	}

	switch in.Kind {
	case dtos.ChatGroupKind:
		in.Title = strings.TrimSpace(in.Title)
		fields.Length("title", in.Title, 1, maxTitleLen)
	case dtos.ChatDirectKind:
		if len(memberIDs) > 1 {
			fields.Add("memberIds", validation.TooMany, validation.Params{"max": 1})
		}
	default: // general chats are made by the system
		fields.Add("kind", validation.InvalidValue)
	}
	return memberIDs, invalid(fields)
}

// ListChatAudience returns who should hear about activity in the chat.
func (uc *chatUsecase) ListChatAudience(ctx context.Context, chatID string) ([]string, error) {
	ids, err := uc.chatRepo.ListMemberIDs(ctx, chatID)
	if err != nil {
		return nil, fmt.Errorf("list chat audience: %w", err)
	}
	return ids, nil
}

// ListRoomAudience returns who should hear about changes to the session's chats.
func (uc *chatUsecase) ListRoomAudience(ctx context.Context, sessionID string) ([]string, error) {
	ids, err := uc.chatRepo.ListRoomUsers(ctx, sessionID)
	if err != nil {
		return nil, fmt.Errorf("list room audience: %w", err)
	}
	return ids, nil
}
