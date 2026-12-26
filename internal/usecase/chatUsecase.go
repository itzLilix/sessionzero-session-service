package usecase

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/itzLilix/sessionzero-session-service/internal/dice"
	"github.com/itzLilix/sessionzero-session-service/internal/entities"
	"github.com/itzLilix/sessionzero-session-service/internal/infrastructure"
	"github.com/itzLilix/sessionzero-session-service/internal/mentions"
	"github.com/itzLilix/sessionzero-shared/dtos"
	"github.com/itzLilix/sessionzero-shared/validation"
	"github.com/rs/zerolog/log"
)

type chatUsecase struct{
	chatRepo ChatRepository
	sessionRepo SessionRepository
	profile ProfileClient
	images ImageUploader
	files  FileStorage
	txManager infrastructure.TxManager
}

func NewChatUsecase(chatRepo ChatRepository, sessionRepo SessionRepository, profile ProfileClient, images ImageUploader, files FileStorage, txManager infrastructure.TxManager) *chatUsecase {
	return &chatUsecase{chatRepo: chatRepo, sessionRepo: sessionRepo, profile: profile, images: images, files: files, txManager: txManager}
}

type ListChatsInput struct {
	RoomID string
	Scope  dtos.SessionType
}

type SendMessageInput struct {
	ChatID        string
	Body          string  
	ReplyToID     *string 
	AttachmentIDs []string // uploaded with UploadFile
	// Formula, if not empty, makes the message a dice roll with Body as its
	// caption. A roll has no attachments.
	Formula string
	// ClientNonce, if not empty, is a UUID the sender made up for the message.
	// Sending again with the same one returns the message already saved.
	ClientNonce string
}

type EditMessageInput struct {
	ChatID      	 string
	MessageID     	 string
	Body          	 string
}

type ListMessagesInput struct {
	ChatID string
	Before *string
	Limit  int
}

const (
	defaultMessagesLimit = 50
	maxMessagesLimit     = 100
	maxMessageLength     = 1000 // in characters, as typed
)

// CanAccessChat reports whether the viewer may read the chat and receive its
// live events. A malformed chat id is a plain denial, not an error.
func (uc *chatUsecase) CanAccessChat(ctx context.Context, chatID string, v *entities.Viewer) (bool, error) {
	if !v.IsAuthenticated() {
		return false, nil
	}
	if _, err := uuid.Parse(chatID); err != nil {
		return false, nil
	}

	allowed, err := uc.chatRepo.CanAccessChat(ctx, chatID, v.UserID)
	if err != nil {
		return false, mapRepoErr("check chat access", err)
	}
	return allowed, nil
}

// requireWritable guards every change to a chat's content.
func (uc *chatUsecase) requireWritable(ctx context.Context, chatID, userID string) error {
	if _, err := uuid.Parse(chatID); err != nil {
		return ErrForbidden
	}
	ok, err := uc.chatRepo.CanWrite(ctx, chatID, userID)
	if err != nil {
		return mapRepoErr("check chat write access", err)
	}
	if !ok {
		return ErrForbidden
	}
	return nil
}

func (uc *chatUsecase) ListForSession(ctx context.Context, sessionID string, v *entities.Viewer) (*dtos.SessionChatsResponse, error) {
	if !v.IsAuthenticated() {
		return nil, ErrUnauthorized
	}
	if sessionID == "" {
		return nil, fmt.Errorf("%w: missing session id", ErrInvalidData)
	}
	
	session, err := uc.sessionRepo.GetByID(ctx, sessionID)
	if err != nil {
		return nil, mapRepoErr("get session", err)
	}
	
	if !v.CanActAs(session.MasterID) {
		isPlayer, err := uc.sessionRepo.IsPlayer(ctx, sessionID, v.UserID)
		if err != nil {
			return nil, mapRepoErr("check session membership", err)
		}
		if !isPlayer {
			return nil, ErrUnauthorized
		}
	}

	items, err := uc.chatRepo.ListSessionChats(ctx, sessionID, v.UserID)
	if err != nil {
		return nil, mapRepoErr("list session chats", err)
	}
	if items == nil {
		items = []dtos.ChatSummary{}
	}

	roomUsers, err := uc.chatRepo.ListRoomUsers(ctx, sessionID)
	if err != nil {
		return nil, mapRepoErr("list room users", err)
	}
	chatIDs := make([]string, len(items))
	for i, c := range items {
		chatIDs[i] = c.ID
	}
	chatUsers, err := uc.chatRepo.ListChatUsers(ctx, chatIDs)
	if err != nil {
		return nil, mapRepoErr("list chat users", err)
	}

	// Names are worth less than the chats themselves.
	var mentioned []string
	for _, c := range items {
		if c.LastMessage != nil && c.LastMessage.Body != nil {
			mentioned = append(mentioned, mentions.UserIDs(*c.LastMessage.Body)...)
			mentioned = append(mentioned, c.LastMessage.Event.Involved()...)
		}
	}
	users, err := uc.profile.GetBriefs(ctx, slices.Concat(roomUsers, chatUsers, mentioned))
	if err != nil {
		log.Error().Err(err).Msg("chat users not loaded; returning an empty map")
	}
	if users == nil {
		users = map[string]dtos.UserBrief{}
	}
	for _, c := range items {
		if c.LastMessage != nil && c.LastMessage.Body != nil {
			text := mentions.Plain(*c.LastMessage.Body, usernames(users))
			c.LastMessage.Body = &text
			nameEvent(c.LastMessage.Event, users)
		}
	}
	return &dtos.SessionChatsResponse{Chats: items, Participants: roomUsers, Users: users}, nil
}

func (uc *chatUsecase) ListMessages(ctx context.Context, in *ListMessagesInput, v *entities.Viewer) (*dtos.MessagePage, error) {
	if !v.IsAuthenticated() {
		return nil, ErrUnauthorized
	}
	if in.Before != nil {
		if _, err := uuid.Parse(*in.Before); err != nil {
			return nil, ErrInvalidData
		}
	}

	allowed, err := uc.CanAccessChat(ctx, in.ChatID, v)
	if err != nil {
		return nil, fmt.Errorf("check chat access: %w", err)
	}
	if !allowed {
		return nil, ErrForbidden
	}

	limit := in.Limit
	switch {
	case limit <= 0:
		limit = defaultMessagesLimit
	case limit > maxMessagesLimit:
		limit = maxMessagesLimit
	}

	// Fetch one extra row to know whether there's a next page without a
	// separate COUNT query.
	rows, err := uc.chatRepo.ListMessages(ctx, &infrastructure.ListMessagesParams{
		ChatID: in.ChatID,
		Before: in.Before,
		Limit:  limit + 1,
	})
	if err != nil {
		return nil, mapRepoErr("list messages", err)
	}

	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}

	uc.nameUsers(ctx, pointers(rows)...)
	hideOthersNonces(v, pointers(rows)...)

	page := &dtos.MessagePage{Messages: rows, HasMore: hasMore}
	if hasMore && len(rows) > 0 {
		last := rows[len(rows)-1].ID
		page.NextCursor = &last
	}
	return page, nil
}

func (uc *chatUsecase) GetMessageById(ctx context.Context, chatID, messageId string, v *entities.Viewer) (*dtos.MessagePayload, error) {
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

	payload, err := uc.chatRepo.GetMessageByID(ctx, chatID, messageId)
	if err != nil {
		return nil, mapRepoErr("get message", err)
	}
	uc.nameUsers(ctx, payload)
	hideOthersNonces(v, payload)
	return payload, nil
}

func hideOthersNonces(v *entities.Viewer, messages ...*dtos.MessagePayload) {
	for _, m := range messages {
		if m.SenderID != v.UserID {
			m.ClientNonce = ""
		}
	}
}

// checkMessageLength is applied before mentions are encoded, which makes the
// stored body longer than what was typed.
func checkMessageLength(body string) error {
	if utf8.RuneCountInString(body) > maxMessageLength {
		return invalidField("body", validation.TooLong, validation.Params{"max": maxMessageLength})
	}
	return nil
}

func (uc *chatUsecase) SendMessage(ctx context.Context, in SendMessageInput, v *entities.Viewer) (*dtos.MessagePayload, error) {
	if !v.IsAuthenticated() {
		return nil, ErrUnauthorized
	}
	if strings.TrimSpace(in.Body) == "" && len(in.AttachmentIDs) == 0 && in.Formula == "" {
		return nil, ErrInvalidData
	}
	if err := checkMessageLength(in.Body); err != nil {
		return nil, err
	}
	var formula dice.Formula
	if in.Formula != "" {
		if len(in.AttachmentIDs) > 0 {
			return nil, ErrInvalidData
		}
		var err error
		if formula, err = dice.Parse(in.Formula); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrInvalidData, err)
		}
	}
	if len(in.AttachmentIDs) > maxAttachments {
		return nil, invalidField("file", validation.TooMany, validation.Params{"max": maxAttachments})
	}
	var nonce *string
	if in.ClientNonce != "" {
		parsed, err := uuid.Parse(in.ClientNonce)
		if err != nil {
			return nil, ErrInvalidData
		}
		s := parsed.String()
		nonce = &s
	}

	if err := uc.requireWritable(ctx, in.ChatID, v.UserID); err != nil {
		return nil, err
	}

	canSend, err := uc.chatRepo.GetSendPermission(ctx, in.ChatID, v.UserID)
	if err != nil {
		return nil, mapRepoErr("get send permission", err)
	}
	if !canSend {
		return nil, ErrForbidden
	}
	if len(in.AttachmentIDs) > 0 {
		if err := uc.requireCanSendFiles(ctx, in.ChatID, v.UserID); err != nil {
			return nil, err
		}
	}

	var reply *dtos.ReplySnippet
	if in.ReplyToID != nil && *in.ReplyToID != "" {
		reply, err = uc.chatRepo.GetReplySnippet(ctx, in.ChatID, *in.ReplyToID)
		if err != nil {
			return nil, mapRepoErr("get reply snippet", err)
		}
	}

	body := uc.encodeMentions(ctx, in.Body)
	newMsg := infrastructure.SaveMessageParams{
		ChatID:           in.ChatID,
		SenderID:         v.UserID,
		Body:             body,
		AttachmentIDs:    in.AttachmentIDs,
		MentionedUserIDs: mentions.UserIDs(body),
		ClientNonce:      nonce,
	}
	if in.ReplyToID != nil {
		newMsg.ReplyTo = reply
	}
	if formula != nil {
		// If the message was already saved, this is dropped for the first roll.
		newMsg.Roll = formula.Roll()
	}

	payload, err := uc.chatRepo.SaveMessage(ctx, &newMsg)
	if err != nil {
		return nil, mapRepoErr("save message", err)
	}
	uc.nameUsers(ctx, payload)
	return payload, nil
}

func (uc *chatUsecase) MarkRead(ctx context.Context, chatID, lastReadMessageID string, v *entities.Viewer) (*dtos.ReadPayload, error) {return nil, nil}
func (uc *chatUsecase) ListReadState(ctx context.Context, chatID string, v *entities.Viewer) ([]dtos.ReadPayload, error) {return nil, nil}

func (uc *chatUsecase) GetPermissions(ctx context.Context, chatID string, v *entities.Viewer) (*dtos.ChatPermissions, error) {
	if !v.IsAuthenticated() {
		return nil, ErrUnauthorized
	}
	perms, err := uc.chatRepo.GetPermissions(ctx, chatID, v.UserID)
	if err != nil {
		return nil, mapRepoErr("get permissions", err)
	}
	return perms, nil
}

func (uc *chatUsecase) EditMessage(ctx context.Context, in EditMessageInput, v *entities.Viewer) (*dtos.MessagePayload, error) {
	if !v.IsAuthenticated() {
		return nil, ErrUnauthorized
	}
	if err := checkMessageLength(in.Body); err != nil {
		return nil, err
	}
	if err := uc.requireWritable(ctx, in.ChatID, v.UserID); err != nil {
		return nil, err
	}

	senderID, isRoll, err := uc.chatRepo.GetMessageOwner(ctx, in.ChatID, in.MessageID)
	if err != nil {
		return nil, mapRepoErr("get message owner", err)
	}
	if senderID != v.UserID || isRoll {
		return nil, ErrForbidden
	}
	if strings.TrimSpace(in.Body) == "" {
		// Only a message with files can do without a text.
		msg, err := uc.chatRepo.GetMessageByID(ctx, in.ChatID, in.MessageID)
		if err != nil {
			return nil, mapRepoErr("get message", err)
		}
		if len(msg.Attachments) == 0 {
			return nil, ErrInvalidData
		}
	}

	body := uc.encodeMentions(ctx, in.Body)
	payload, err := uc.chatRepo.EditMessage(ctx, &infrastructure.EditMessageParams{
		ChatID:           in.ChatID,
		MessageID:        in.MessageID,
		Body:             body,
		MentionedUserIDs: mentions.UserIDs(body),
	})
	if err != nil {
		return nil, mapRepoErr("edit message", err)
	}
	uc.nameUsers(ctx, payload)
	return payload, nil
}

func (uc *chatUsecase) ListPinned(ctx context.Context, chatID string, v *entities.Viewer) ([]dtos.PinPayload, error) {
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

	items, err := uc.chatRepo.ListPinned(ctx, chatID)
	if err != nil {
		return nil, mapRepoErr("list pinned messages", err)
	}
	if items == nil {
		items = []dtos.PinPayload{}
	}
	return items, nil
}

func (uc *chatUsecase) SetPinned(ctx context.Context, chatID, messageID string, pinned bool, v *entities.Viewer) (*dtos.PinPayload, error) {
	if !v.IsAuthenticated() {
		return nil, ErrUnauthorized
	}

	if err := uc.requireWritable(ctx, chatID, v.UserID); err != nil {
		return nil, err
	}

	perms, err := uc.chatRepo.GetPermissions(ctx, chatID, v.UserID)
	if err != nil {
		return nil, mapRepoErr("get permissions", err)
	}
	if !perms.CanPinMessages {
		return nil, ErrForbidden
	}

	payload, err := uc.chatRepo.SetPinned(ctx, chatID, messageID, pinned, v.UserID)
	if err != nil {
		return nil, mapRepoErr("set pinned", err)
	}
	return payload, nil
}

func (uc *chatUsecase) DeleteMessage(ctx context.Context, chatID, messageID string, v *entities.Viewer) error {
	if !v.IsAuthenticated() {
		return ErrUnauthorized
	}
	if err := uc.requireWritable(ctx, chatID, v.UserID); err != nil {
		return err
	}

	senderID, isRoll, err := uc.chatRepo.GetMessageOwner(ctx, chatID, messageID)
	if err != nil {
		return mapRepoErr("get message owner", err)
	}

	// An event has no sender, and nobody may delete it.
	if senderID == "" {
		return ErrForbidden
	}
	// One's own roll could be deleted for its result, so that takes the
	// permission too.
	if senderID != v.UserID || isRoll {
		perms, err := uc.chatRepo.GetPermissions(ctx, chatID, v.UserID)
		if err != nil {
			return mapRepoErr("get permissions", err)
		}
		if !perms.CanDeleteMessages {
			return ErrForbidden
		}
	}

	fileIDs, err := uc.chatRepo.DeleteMessage(ctx, chatID, messageID)
	if err != nil {
		return mapRepoErr("delete message", err)
	}
	for _, id := range fileIDs {
		// Nobody can reach the file any more. If it can't be deleted now, say
		// because it is being downloaded, that is no reason to fail.
		_ = uc.files.Delete(id)
	}
	return nil
}