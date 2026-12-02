// Package apierr implements the error envelope from §7 of the API contract.
//
// Every non-2xx response has the body:
//
//	{ "error": { "code": "not_found", "message": "album 7 does not exist" } }
package apierr

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
)

// Code is one of the fixed set of machine-readable error codes in §7.
type Code string

const (
	CodeBadRequest          Code = "bad_request"
	CodeUnauthorized        Code = "unauthorized"
	CodeForbidden           Code = "forbidden"
	CodeNotFound            Code = "not_found"
	CodeConflict            Code = "conflict"
	CodeRateLimited         Code = "rate_limited"
	CodeProviderUnavailable Code = "provider_unavailable"
	CodeInternal            Code = "internal"
)

// HTTPStatus maps a code to its response status.
func (c Code) HTTPStatus() int {
	switch c {
	case CodeBadRequest:
		return http.StatusBadRequest
	case CodeUnauthorized:
		return http.StatusUnauthorized
	case CodeForbidden:
		return http.StatusForbidden
	case CodeNotFound:
		return http.StatusNotFound
	case CodeConflict:
		return http.StatusConflict
	case CodeRateLimited:
		return http.StatusTooManyRequests
	case CodeProviderUnavailable:
		// 503: the library still works, only acquisition is down.
		return http.StatusServiceUnavailable
	default:
		return http.StatusInternalServerError
	}
}

// Error is an API-level error carrying a contract code and a client-safe message.
type Error struct {
	Code    Code
	Message string
	// Err is an optional internal cause. It is logged, never serialised.
	Err error
}

func (e *Error) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("%s: %s: %v", e.Code, e.Message, e.Err)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

func (e *Error) Unwrap() error { return e.Err }

// New builds an Error with a formatted message.
func New(code Code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// Wrap builds an Error with an internal cause that is logged but not returned.
func Wrap(code Code, err error, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...), Err: err}
}

func BadRequest(format string, args ...any) *Error {
	return New(CodeBadRequest, format, args...)
}
func Unauthorized(format string, args ...any) *Error {
	return New(CodeUnauthorized, format, args...)
}
func Forbidden(format string, args ...any) *Error { return New(CodeForbidden, format, args...) }
func NotFound(format string, args ...any) *Error  { return New(CodeNotFound, format, args...) }
func Conflict(format string, args ...any) *Error  { return New(CodeConflict, format, args...) }
func RateLimited(format string, args ...any) *Error {
	return New(CodeRateLimited, format, args...)
}
func ProviderUnavailable(err error, format string, args ...any) *Error {
	return Wrap(CodeProviderUnavailable, err, format, args...)
}
func Internal(err error, format string, args ...any) *Error {
	return Wrap(CodeInternal, err, format, args...)
}

type envelope struct {
	Error body `json:"error"`
}

type body struct {
	Code    Code   `json:"code"`
	Message string `json:"message"`
}

// Write serialises err as the contract error envelope. Any error that is not an
// *Error is reported as a generic internal error, so internal details never
// reach a client.
func Write(w http.ResponseWriter, r *http.Request, err error) {
	var e *Error
	if !errors.As(err, &e) {
		e = Internal(err, "internal server error")
	}

	if e.Code == CodeInternal {
		slog.ErrorContext(r.Context(), "request failed",
			"method", r.Method, "path", r.URL.Path, "code", string(e.Code), "err", e.Error())
	} else {
		slog.DebugContext(r.Context(), "request rejected",
			"method", r.Method, "path", r.URL.Path, "code", string(e.Code), "err", e.Error())
	}

	status := e.Code.HTTPStatus()
	msg := e.Message
	if e.Code == CodeInternal {
		msg = "internal server error"
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(envelope{Error: body{Code: e.Code, Message: msg}})
}
