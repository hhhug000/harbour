// Package apperr carries errors that are safe to show to the user.
package apperr

import (
	"cmp"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type Error struct {
	Status  int
	Message string
}

func (e *Error) Error() string { return e.Message }

func New(status int, format string, args ...any) error {
	return &Error{status, fmt.Sprintf(format, args...)}
}

func Invalid(format string, args ...any) error {
	return New(http.StatusBadRequest, format, args...)
}
func Conflict(format string, args ...any) error { return New(http.StatusConflict, format, args...) }

var NotFound = New(http.StatusNotFound, "not found")

// FromDB translates constraint violations; other errors pass through.
func FromDB(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return NotFound
	}
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		switch pg.Code {
		case "23505":
			return Conflict("that already exists")
		case "23503":
			if strings.Contains(pg.Detail, "is still referenced") {
				return Conflict("it is still in use")
			}
			return Invalid("something it refers to does not exist")
		case "23514", "22P02", "23502", "22003":
			return Invalid("a value is not allowed (%s)", cmp.Or(pg.ConstraintName, pg.ColumnName, "format"))
		}
	}
	return err
}
