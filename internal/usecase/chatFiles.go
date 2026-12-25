package usecase

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net/http"
	"path"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/itzLilix/sessionzero-session-service/internal/entities"
	"github.com/itzLilix/sessionzero-session-service/internal/infrastructure"
	"github.com/itzLilix/sessionzero-shared/dtos"
	"github.com/itzLilix/sessionzero-shared/validation"
)

const (
	maxAttachments    = 10
	maxFileNameLength = 255
	maxMediaDimension = 1 << 16
	maxDurationMs     = 7 * 24 * 60 * 60 * 1000
)

type UploadChatFileInput struct {
	ChatID   string
	FileName string
	// Size is what the client announced; a connection lost halfway delivers less.
	Size int64
	// Width and Height are those of an image or a video, or zero if unknown.
	Width  int
	Height int
	// DurationMs is that of audio or a video, or zero if unknown.
	DurationMs int
	Content    io.Reader
}

type ChatFile struct {
	dtos.Attachment
	Content io.ReadSeekCloser
}

// UploadFile stores a file to be sent to the chat with a later message.
func (uc *chatUsecase) UploadFile(ctx context.Context, in UploadChatFileInput, v *entities.Viewer) (*dtos.Attachment, error) {
	if !v.IsAuthenticated() {
		return nil, ErrUnauthorized
	}
	if err := uc.requireCanSendFiles(ctx, in.ChatID, v.UserID); err != nil {
		return nil, err
	}
	if in.Size <= 0 {
		return nil, invalidField("file", validation.Required)
	}

	content := bufio.NewReader(in.Content)
	head, _ := content.Peek(512) // shorter files give what they have
	file := &dtos.Attachment{
		ID:       uuid.NewString(),
		FileName: cleanFileName(in.FileName),
	}
	file.MIMEType = detectMIMEType(file.FileName, head)
	kind, _, _ := strings.Cut(file.MIMEType, "/")
	if (kind == "image" || kind == "video") && validDimension(in.Width) && validDimension(in.Height) {
		file.Width, file.Height = &in.Width, &in.Height
	}
	if (kind == "audio" || kind == "video") && in.DurationMs > 0 && in.DurationMs <= maxDurationMs {
		file.DurationMs = &in.DurationMs
	}

	size, err := uc.files.Save(file.ID, content)
	if errors.Is(err, infrastructure.ErrFileTooLarge) {
		return nil, ErrFileTooLarge
	}
	if err != nil {
		return nil, errors.Join(err, ErrInternal)
	}
	file.SizeBytes = size
	if size != in.Size {
		_ = uc.files.Delete(file.ID)
		return nil, ErrInvalidData
	}

	err = uc.chatRepo.AddAttachment(ctx, &infrastructure.AddAttachmentParams{
		ID:         file.ID,
		ChatID:     in.ChatID,
		UploaderID: v.UserID,
		FileName:   file.FileName,
		MIMEType:   file.MIMEType,
		SizeBytes:  file.SizeBytes,
		Width:      file.Width,
		Height:     file.Height,
		DurationMs: file.DurationMs,
	})
	if err != nil {
		_ = uc.files.Delete(file.ID)
		return nil, mapRepoErr("add attachment", err)
	}
	return file, nil
}

// OpenFile gives a sent file to those who can read the chat. The caller closes
// its content.
func (uc *chatUsecase) OpenFile(ctx context.Context, chatID, fileID string, v *entities.Viewer) (*ChatFile, error) {
	if !v.IsAuthenticated() {
		return nil, ErrUnauthorized
	}
	allowed, err := uc.CanAccessChat(ctx, chatID, v)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, ErrForbidden
	}

	file, err := uc.chatRepo.GetSentAttachment(ctx, chatID, fileID)
	if err != nil {
		return nil, mapRepoErr("get attachment", err)
	}
	content, err := uc.files.Open(file.ID)
	if err != nil {
		return nil, mapRepoErr("open file", err)
	}
	return &ChatFile{Attachment: *file, Content: content}, nil
}

// DiscardFile deletes a file the viewer uploaded but did not send.
func (uc *chatUsecase) DiscardFile(ctx context.Context, chatID, fileID string, v *entities.Viewer) error {
	if !v.IsAuthenticated() {
		return ErrUnauthorized
	}
	if err := uc.chatRepo.DeleteUnsentAttachment(ctx, chatID, fileID, v.UserID); err != nil {
		return mapRepoErr("discard attachment", err)
	}
	if err := uc.files.Delete(fileID); err != nil {
		return errors.Join(err, ErrInternal)
	}
	return nil
}

// DeleteAbandonedFiles deletes the files uploaded before the given time that
// belong to no message: they were not sent, or their chat is gone. It returns
// their number.
func (uc *chatUsecase) DeleteAbandonedFiles(ctx context.Context, before time.Time) (int, error) {
	if err := uc.chatRepo.DeleteUnsentAttachments(ctx, before); err != nil {
		return 0, err
	}
	keys, err := uc.files.ListOlder(before)
	if err != nil {
		return 0, err
	}
	// Anything else was not put there by us.
	keys = slices.DeleteFunc(keys, func(key string) bool { return uuid.Validate(key) != nil })

	deleted := 0
	for batch := range slices.Chunk(keys, 1000) {
		known, err := uc.chatRepo.ListKnownAttachments(ctx, batch)
		if err != nil {
			return deleted, err
		}
		for _, key := range batch {
			if slices.Contains(known, key) {
				continue
			}
			if err := uc.files.Delete(key); err != nil {
				return deleted, err
			}
			deleted++
		}
	}
	return deleted, nil
}

func (uc *chatUsecase) requireCanSendFiles(ctx context.Context, chatID, userID string) error {
	if err := uc.requireWritable(ctx, chatID, userID); err != nil {
		return err
	}
	perms, err := uc.chatRepo.GetPermissions(ctx, chatID, userID)
	if err != nil {
		return mapRepoErr("get permissions", err)
	}
	if !perms.CanSendMessages || !perms.CanSendFiles {
		return ErrForbidden
	}
	return nil
}

func validDimension(pixels int) bool {
	return pixels > 0 && pixels <= maxMediaDimension
}

// cleanFileName keeps only the last path element, without control characters,
// and shortens long names while keeping the extension.
func cleanFileName(name string) string {
	name = strings.ToValidUTF8(name, "")
	name = path.Base(strings.ReplaceAll(name, `\`, "/"))
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return -1
		}
		return r
	}, name))
	if name == "" || name == "." || name == "/" {
		return "file"
	}

	if runes := []rune(name); len(runes) > maxFileNameLength {
		ext := []rune(path.Ext(name))
		if len(ext) > 20 {
			ext = nil
		}
		name = string(runes[:maxFileNameLength-len(ext)]) + string(ext)
	}
	return name
}

// mediaTypes are the formats browsers can show or play. They are recognized by
// extension where the content alone is ambiguous, as in MP3 without tags.
var mediaTypes = map[string]string{
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".png":  "image/png",
	".gif":  "image/gif",
	".webp": "image/webp",
	".mp3":  "audio/mpeg",
	".m4a":  "audio/mp4",
	".aac":  "audio/aac",
	".flac": "audio/flac",
	".wav":  "audio/wav",
	".ogg":  "audio/ogg",
	".oga":  "audio/ogg",
	".opus": "audio/ogg",
	".mp4":  "video/mp4",
	".m4v":  "video/mp4",
	".webm": "video/webm",
	".mov":  "video/quicktime",
	".ogv":  "video/ogg",
	".pdf":  "application/pdf",
}

func detectMIMEType(name string, head []byte) string {
	if known, ok := mediaTypes[strings.ToLower(path.Ext(name))]; ok {
		return known
	}
	detected, _, _ := strings.Cut(http.DetectContentType(head), ";")
	return detected
}

// IsInlineType reports whether a file may be opened by the browser on our
// origin. Anything able to run scripts, such as HTML or SVG, may not.
func IsInlineType(mimeType string) bool {
	switch mimeType {
	case "image/jpeg", "image/png", "image/gif", "image/webp":
		return true
	}
	return strings.HasPrefix(mimeType, "audio/") || strings.HasPrefix(mimeType, "video/")
}
