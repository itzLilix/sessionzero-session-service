package middleware

import (
	"fmt"
	"runtime/debug"

	"github.com/gofiber/fiber/v3"
	fiberrecover "github.com/gofiber/fiber/v3/middleware/recover"
	"github.com/rs/zerolog"
)

// Recover keeps a panicking handler from taking the whole process down: the
// panic is logged with its stack and the client gets a bare 500.
func Recover(log zerolog.Logger) fiber.Handler {
	return fiberrecover.New(fiberrecover.Config{
		PanicHandler: func(c fiber.Ctx, r any) error {
			log.Error().
				Str("method", c.Method()).
				Str("path", c.Path()).
				Str("panic", fmt.Sprint(r)).
				Str("stack", string(debug.Stack())).
				Msg("handler panicked")
			return fiber.ErrInternalServerError
		},
	})
}
