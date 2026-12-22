package store

import (
	"errors"
	"fmt"
	"net/http"
)

// Error codes. Each maps to one CLI exit code and one HTTP status (CONTRACT.md sections 4.1
// and 5.2), so the CLI and the server never translate errors on their own.
const (
	CodeInternal    = "internal"
	CodeBadRequest  = "bad_request"
	CodeNotFound    = "not_found"
	CodeNoBoard     = "no_board"
	CodeLeaseHeld   = "lease_held"
	CodeInvalid     = "invalid"
	CodeStale       = "stale"
	CodeLockTimeout = "lock_timeout"
	CodeSchema      = "schema"
)

// Error is every failure the store reports on purpose. Card is the current view of the card
// when the caller needs it to recover (a stale edit), else nil.
type Error struct {
	Code    string
	Message string
	Card    *View
}

func (e *Error) Error() string { return e.Message }

func errorf(code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// CodeOf is the store code of err, CodeInternal for errors the store did not make.
func CodeOf(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return CodeInternal
}

// ExitCode is the CLI exit status for err; 0 for nil.
func ExitCode(err error) int {
	if err == nil {
		return 0
	}
	switch CodeOf(err) {
	case CodeBadRequest:
		return 2
	case CodeNotFound:
		return 3
	case CodeNoBoard:
		return 4
	case CodeLeaseHeld:
		return 5
	case CodeInvalid:
		return 6
	case CodeStale:
		return 7
	case CodeLockTimeout:
		return 8
	case CodeSchema:
		return 9
	}
	return 1
}

// HTTPStatus is the response status for err; 200 for nil.
func HTTPStatus(err error) int {
	if err == nil {
		return http.StatusOK
	}
	switch CodeOf(err) {
	case CodeBadRequest:
		return http.StatusBadRequest
	case CodeNotFound:
		return http.StatusNotFound
	case CodeLeaseHeld, CodeStale:
		return http.StatusConflict
	case CodeInvalid:
		return http.StatusUnprocessableEntity
	case CodeLockTimeout:
		return http.StatusServiceUnavailable
	}
	return http.StatusInternalServerError
}
