package infrastructure

import (
	"errors"

	"github.com/jackc/pgx/v5/pgconn"
)

var (
	ErrAlreadyExists = errors.New("item already exists")
	ErrNotFound      = errors.New("row not found")
	ErrNoSeats      = errors.New("no free seats")
	ErrPlayerKicked = errors.New("player was kicked")
	ErrInvalidData  = errors.New("invalid data")
)

// IsMalformedInput reports whether Postgres rejected a value that cannot be
// parsed as the column's type, e.g. a path parameter that is not a UUID.
func IsMalformedInput(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "22P02"
}
