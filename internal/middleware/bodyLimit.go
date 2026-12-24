package middleware

import (
	"github.com/gofiber/fiber/v3"
)

// BodyLimit rejects large bodies before they are read. With body streaming on,
// Fiber's own limit only decides how much is buffered up front. skip picks the
// requests that read their body as a stream and limit it themselves.
func BodyLimit(limit int, skip func(c fiber.Ctx) bool) fiber.Handler {
	return func(c fiber.Ctx) error {
		// -1 is a chunked body, whose size isn't known in advance.
		size := c.Request().Header.ContentLength()
		if (size > limit || size == -1) && !skip(c) {
			c.Response().SetConnectionClose() // the body is left unread
			return fiber.ErrRequestEntityTooLarge
		}
		return c.Next()
	}
}
