package handlers

import (
	"errors"
	"fmt"
	"io"
	"mime"
	"net/url"
	"strconv"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/itzLilix/sessionzero-session-service/internal/entities"
	uc "github.com/itzLilix/sessionzero-session-service/internal/usecase"
)

const fileNameHeader = "X-File-Name"

// IsFileUpload matches the requests whose body is streamed to the storage
// instead of being buffered.
func IsFileUpload(c fiber.Ctx) bool {
	return c.Method() == fiber.MethodPost &&
		strings.HasPrefix(c.Path(), "/v1/chats/") && strings.HasSuffix(c.Path(), "/files")
}

// @Summary      Upload a file to send to a chat
// @Description  The body is the file itself. The returned id goes to attachmentIds of a message.
// @Tags         chats
// @Security     CookieAuth
// @Accept       octet-stream
// @Produce      json
// @Param        chatId       path    string  true  "Chat ID"
// @Param        X-File-Name  header  string  true  "Percent-encoded file name"
// @Param        width        query   int     false  "Width of an image or a video, in pixels"
// @Param        height       query   int     false  "Height of an image or a video, in pixels"
// @Param        durationMs   query   int     false  "Duration of audio or a video, in milliseconds"
// @Success      201  {object}  dtos.Attachment
// @Failure      400  {object}  ErrorResponse
// @Failure      403  {object}  ErrorResponse
// @Router       /v1/chats/{chatId}/files [post]
func (h *chatHandler) uploadFile(c fiber.Ctx) error {
	name, err := url.PathUnescape(c.Get(fileNameHeader))
	if err != nil {
		name = ""
	}
	body := c.Request().BodyStream()
	if body == nil {
		body = strings.NewReader("")
	}

	// Zero, that is, unknown, if absent or malformed.
	width, _ := strconv.Atoi(c.Query("width"))
	height, _ := strconv.Atoi(c.Query("height"))
	durationMs, _ := strconv.Atoi(c.Query("durationMs"))

	file, err := h.uc.UploadFile(c.Context(), uc.UploadChatFileInput{
		ChatID:     c.Params("chatId"),
		FileName:   name,
		Size:       int64(c.Request().Header.ContentLength()),
		Width:      width,
		Height:     height,
		DurationMs: durationMs,
		Content:    body,
	}, entities.BuildViewerFromCtx(c))
	if err != nil {
		// The rest of the body may be unread, so the connection can't be reused.
		c.Response().SetConnectionClose()
		h.log.Warn().Err(err).Str("chat_id", c.Params("chatId")).Msg("upload chat file failed")
		return handleErr(c, err)
	}
	return c.Status(fiber.StatusCreated).JSON(file)
}

// @Summary      Get a file sent to a chat
// @Tags         chats
// @Security     CookieAuth
// @Param        chatId    path   string  true   "Chat ID"
// @Param        fileId    path   string  true   "File ID"
// @Param        download  query  bool    false  "Save instead of opening"
// @Success      200
// @Success      206
// @Failure      403  {object}  ErrorResponse
// @Failure      404  {object}  ErrorResponse
// @Router       /v1/chats/{chatId}/files/{fileId} [get]
func (h *chatHandler) getFile(c fiber.Ctx) error {
	file, err := h.uc.OpenFile(c.Context(), c.Params("chatId"), c.Params("fileId"), entities.BuildViewerFromCtx(c))
	if err != nil {
		return handleErr(c, err)
	}

	contentType, disposition := fiber.MIMEOctetStream, "attachment"
	if uc.IsInlineType(file.MIMEType) {
		contentType = file.MIMEType
		if c.Query("download") == "" {
			disposition = "inline"
		}
	}
	c.Set(fiber.HeaderContentType, contentType)
	c.Set(fiber.HeaderContentDisposition, mime.FormatMediaType(disposition, map[string]string{"filename": file.FileName}))
	c.Set(fiber.HeaderXContentTypeOptions, "nosniff")
	c.Set(fiber.HeaderContentSecurityPolicy, "default-src 'none'; sandbox")
	c.Set(fiber.HeaderCacheControl, "private, max-age=3600")
	c.Set(fiber.HeaderAcceptRanges, "bytes")

	start, length := int64(0), file.SizeBytes
	if c.Get(fiber.HeaderRange) != "" {
		ranges, err := c.Range(file.SizeBytes)
		switch {
		case errors.Is(err, fiber.ErrRangeUnsatisfiable):
			file.Content.Close()
			c.Set(fiber.HeaderContentRange, fmt.Sprintf("bytes */%d", file.SizeBytes))
			return c.SendStatus(fiber.StatusRequestedRangeNotSatisfiable)
		case err == nil && len(ranges.Ranges) == 1:
			r := ranges.Ranges[0]
			start, length = r.Start, r.End-r.Start+1
			c.Status(fiber.StatusPartialContent)
			c.Set(fiber.HeaderContentRange, fmt.Sprintf("bytes %d-%d/%d", r.Start, r.End, file.SizeBytes))
		}
		// Malformed and multiple ranges get the whole file, as the spec allows.
	}
	if _, err := file.Content.Seek(start, io.SeekStart); err != nil {
		file.Content.Close()
		return handleErr(c, err)
	}

	return c.SendStream(struct {
		io.Reader
		io.Closer
	}{io.LimitReader(file.Content, length), file.Content}, int(length))
}

// @Summary      Delete an uploaded file that was not sent
// @Tags         chats
// @Security     CookieAuth
// @Param        chatId  path  string  true  "Chat ID"
// @Param        fileId  path  string  true  "File ID"
// @Success      204
// @Failure      404  {object}  ErrorResponse
// @Router       /v1/chats/{chatId}/files/{fileId} [delete]
func (h *chatHandler) discardFile(c fiber.Ctx) error {
	err := h.uc.DiscardFile(c.Context(), c.Params("chatId"), c.Params("fileId"), entities.BuildViewerFromCtx(c))
	if err != nil {
		return handleErr(c, err)
	}
	return c.SendStatus(fiber.StatusNoContent)
}
