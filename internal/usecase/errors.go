package usecase

import (
	"errors"
	"fmt"

	"github.com/itzLilix/sessionzero-session-service/internal/infrastructure"
	"github.com/itzLilix/sessionzero-shared/cursor"
	"github.com/itzLilix/sessionzero-shared/validation"
)

var (
	ErrInternal            = errors.New("internal error")
	ErrInvalidData         = errors.New("invalid request data")
	ErrInvalidCursor         = errors.New("invalid request cursor")
	ErrSystemAlreadyExists = errors.New("game system already exists")

	ErrNotFound        = errors.New("not found")
	ErrForbidden       = errors.New("forbidden")
	ErrConflict        = errors.New("conflict")
	ErrSeatUnavailable = errors.New("no free seats")
	ErrInvalidStatus   = errors.New("invalid status")
	ErrUnauthorized   = errors.New("unauthorized")

	ErrFileTooLarge = errors.New("file too large")
	ErrInvalidFileType = errors.New("invalid file type")
)

// invalid is ErrInvalidData naming the rejected fields, or nil if there are none.
func invalid(fields validation.Fields) error {
	if len(fields) == 0 {
		return nil
	}
	return fmt.Errorf("%w: %w", ErrInvalidData, fields)
}

func invalidField(field, code string, params ...validation.Params) error {
	var fields validation.Fields
	fields.Add(field, code, params...)
	return invalid(fields)
}

// joinInvalid merges the fields of several validation errors into one.
func joinInvalid(errs ...error) error {
	var fields validation.Fields
	for _, err := range errs {
		fields = append(fields, validation.From(err)...)
	}
	return invalid(fields)
}

func mapRepoErr(op string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, infrastructure.ErrAlreadyExists) {
		return ErrConflict
	}
	if errors.Is(err, infrastructure.ErrNotFound) {
		return ErrNotFound
	}
	if errors.Is(err, infrastructure.ErrInvalidData) || infrastructure.IsMalformedInput(err) {
		return ErrInvalidData
	}
	if errors.Is(err, cursor.ErrInvalidCursor) {
		return fmt.Errorf("%s: %w: invalid cursor", op, ErrInvalidCursor)
	}
	if errors.Is(err, infrastructure.ErrNoSeats)      { return ErrSeatUnavailable }
	if errors.Is(err, infrastructure.ErrPlayerKicked) { return ErrForbidden }
	return errors.Join(fmt.Errorf("%s: %w", op, err), ErrInternal)
}