package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/errs"
)

// HandlerFunc defines the signature of a route handler.
type HandlerFunc func(w http.ResponseWriter, r *http.Request)

// Route maps a URL pattern and HTTP method to a [HandlerFunc].
type Route struct {
	Path    string
	Method  string
	Handler HandlerFunc
}

// Router provides route definitions to [Server.CreateMux].
type Router interface {
	Routes() []Route
}

// NewRoute constructs a Route with the given path, method, and handler.
func NewRoute(path, method string, handler HandlerFunc) Route {
	return Route{
		Path:    path,
		Method:  method,
		Handler: handler,
	}
}

// GetRoute creates a GET route helper.
func GetRoute(path string, handler HandlerFunc) Route {
	return NewRoute(path, http.MethodGet, handler)
}

// PostRoute creates a POST route helper.
func PostRoute(path string, handler HandlerFunc) Route {
	return NewRoute(path, http.MethodPost, handler)
}

// PutRoute creates a PUT route helper.
func PutRoute(path string, handler HandlerFunc) Route {
	return NewRoute(path, http.MethodPut, handler)
}

// PatchRoute creates a PATCH route helper.
func PatchRoute(path string, handler HandlerFunc) Route {
	return NewRoute(path, http.MethodPatch, handler)
}

// DeleteRoute creates a DELETE route helper.
func DeleteRoute(path string, handler HandlerFunc) Route {
	return NewRoute(path, http.MethodDelete, handler)
}

// WriteJSON sets the Content-Type header to application/json, writes the given
// HTTP status code, and serializes data as JSON to the response writer.
func WriteJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)

	if data != nil {
		if b, ok := data.([]byte); ok {
			_, _ = w.Write(b)
			return
		}
		_ = json.NewEncoder(w).Encode(data)
	}
}

// WriteListJSON writes items as a JSON array, encoding nil slices as [] instead of null.
func WriteListJSON[T any](w http.ResponseWriter, status int, items []T) {
	if items == nil {
		items = []T{}
	}
	WriteJSON(w, status, items)
}

// WriteBadRequest writes a 400 Bad Request error response with a standardized
// api.Error envelope.
func WriteBadRequest(w http.ResponseWriter, msg string) {
	WriteError(w, errs.E(errs.Invalid, msg))
}

func WriteError(w http.ResponseWriter, err error) {
	if err == nil {
		return
	}

	kind := errs.KindOf(err)
	if kind == errs.Other {
		kind = errs.Internal
	}

	status, code := statusForKind(kind)
	if override := errs.CodeOf(err); override != "" {
		code = override
	}

	msg := err.Error()
	if e, ok := err.(*api.Error); ok {
		if e == nil {
			msg = ""
		} else {
			msg = e.Message
		}
	}
	WriteJSON(w, status, api.Error{Kind: kind, Code: code, Message: msg, Details: errs.DetailsOf(err)})
}

func statusForKind(kind errs.Kind) (int, api.ErrorCode) {
	switch kind {
	case errs.Invalid:
		return http.StatusBadRequest, api.ErrCodeBadRequest
	case errs.NotFound:
		return http.StatusNotFound, api.ErrCodeNotFound
	case errs.Conflict:
		return http.StatusConflict, api.ErrCodeConflict
	case errs.Permission:
		return http.StatusForbidden, api.ErrCodeForbidden
	case errs.Unauthorized:
		return http.StatusUnauthorized, api.ErrCodeUnauthorized
	case errs.TooLarge:
		return http.StatusRequestEntityTooLarge, api.ErrCodePayloadTooLarge
	case errs.Unavailable:
		return http.StatusServiceUnavailable, api.ErrCodeUnavailable
	default:
		return http.StatusInternalServerError, api.ErrCodeInternal
	}
}

func DecodeJSON[T any](r *http.Request) (T, error) {
	return decodeBody[T](r, false)
}

func DecodeOptionalJSON[T any](r *http.Request) (T, error) {
	return decodeBody[T](r, true)
}

func decodeBody[T any](r *http.Request, optional bool) (T, error) {
	var v T
	var data []byte

	var err error
	if r.Body != nil {
		data, err = io.ReadAll(http.MaxBytesReader(nil, r.Body, api.MaxExecFrameBytes))
	}

	if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
		return v, errs.E(errs.TooLarge, api.ErrCodePayloadTooLarge, err)
	}

	if err == nil {
		if optional && len(bytes.TrimSpace(data)) == 0 {
			return v, nil
		}
		err = json.Unmarshal(data, &v)
	}

	if err != nil {
		return v, errs.E(errs.Invalid, api.ErrCodeBadRequest, err)
	}

	return v, nil
}
