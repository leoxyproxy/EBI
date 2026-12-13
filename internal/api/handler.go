//go:build linux

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"time"

	"ebi/internal/container"
	"ebi/internal/features"
)

// Handler implements Backend on top of a container manager.
type Handler struct {
	Mgr     *container.Manager
	Version string
	Socket  string
}

type idParams struct {
	ID string `json:"id"`
}

type stopParams struct {
	ID             string `json:"id"`
	TimeoutSeconds int    `json:"timeout_seconds"`
}

type deleteParams struct {
	ID    string `json:"id"`
	Force bool   `json:"force"`
}

type logsParams struct {
	ID     string `json:"id"`
	Offset int64  `json:"offset"`
	Tail   int    `json:"tail"`
	Limit  int    `json:"limit"`
}

// Dispatch routes a method call.
func (h *Handler) Dispatch(ctx context.Context, method string, params json.RawMessage) (any, *Error) {
	switch method {
	case "runtime.info":
		if e := noParams(params); e != nil {
			return nil, e
		}
		return map[string]any{
			"version": h.Version, "protocol": Protocol, "pid": os.Getpid(), "euid": os.Geteuid(),
			"data_dir": h.Mgr.DataDir, "socket": h.Socket,
		}, nil
	case "runtime.features":
		if e := noParams(params); e != nil {
			return nil, e
		}
		return features.NewProber(h.Mgr.DataDir).Run(ctx, features.All), nil
	case "containers.list":
		if e := noParams(params); e != nil {
			return nil, e
		}
		return wrap(h.Mgr.List())
	case "containers.create":
		var p container.CreateRequest
		if e := decode(params, &p); e != nil {
			return nil, e
		}
		return wrap(h.Mgr.Create(p))
	case "containers.start":
		var p idParams
		if e := decode(params, &p); e != nil {
			return nil, e
		}
		return wrap(h.Mgr.Start(p.ID))
	case "containers.stop":
		var p stopParams
		if e := decode(params, &p); e != nil {
			return nil, e
		}
		if p.TimeoutSeconds < 0 || p.TimeoutSeconds > 600 {
			return nil, &Error{Code: CodeInvalidParams, Message: "timeout_seconds must be between 0 and 600"}
		}
		return wrap(h.Mgr.Stop(p.ID, time.Duration(p.TimeoutSeconds)*time.Second))
	case "containers.delete":
		var p deleteParams
		if e := decode(params, &p); e != nil {
			return nil, e
		}
		if err := h.Mgr.Delete(p.ID, p.Force); err != nil {
			return nil, mapErr(err)
		}
		return map[string]bool{"deleted": true}, nil
	case "containers.inspect":
		var p idParams
		if e := decode(params, &p); e != nil {
			return nil, e
		}
		return wrap(h.Mgr.Inspect(p.ID))
	case "containers.logs":
		var p logsParams
		if e := decode(params, &p); e != nil {
			return nil, e
		}
		return wrap(h.Mgr.Logs(p.ID, p.Offset, p.Tail, p.Limit))
	case "containers.stats":
		var p idParams
		if e := decode(params, &p); e != nil {
			return nil, e
		}
		return wrap(h.Mgr.Stats(p.ID))
	}
	return nil, &Error{Code: CodeMethodNotFound, Message: "unknown method " + method}
}

func wrap[T any](v T, err error) (any, *Error) {
	if err != nil {
		return nil, mapErr(err)
	}
	return v, nil
}

func mapErr(err error) *Error {
	var ce *container.Error
	if errors.As(err, &ce) {
		return &Error{Code: ce.Code, Message: ce.Message}
	}
	return &Error{Code: CodeInternal, Message: err.Error()}
}

func noParams(p json.RawMessage) *Error {
	if len(bytes.TrimSpace(p)) == 0 || string(bytes.TrimSpace(p)) == "null" || string(bytes.TrimSpace(p)) == "{}" {
		return nil
	}
	return &Error{Code: CodeInvalidParams, Message: "this method takes no parameters"}
}

// decode parses params strictly: unknown fields are errors, so typos in a
// request are reported instead of silently ignored.
func decode(p json.RawMessage, v any) *Error {
	if t := bytes.TrimSpace(p); len(t) == 0 || string(t) == "null" {
		return &Error{Code: CodeInvalidParams, Message: "parameters are required"}
	}
	dec := json.NewDecoder(bytes.NewReader(p))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return &Error{Code: CodeInvalidParams, Message: "invalid parameters: " + err.Error()}
	}
	if dec.More() {
		return &Error{Code: CodeInvalidParams, Message: "invalid parameters: trailing data"}
	}
	return nil
}
