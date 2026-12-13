//go:build linux

// Package api implements EBI's local management API: newline-delimited JSON
// requests and responses over a Unix domain socket, restricted to the user who
// runs the server. The same stream can be relayed over stdio (see Bridge) so a
// Windows application can reach the runtime inside WSL2 without any network
// listener.
package api

import "encoding/json"

// Protocol is the wire protocol version, announced in the hello line.
const Protocol = 1

// Magic identifies an EBI API stream in the hello line.
const Magic = "ebi-api"

// Limits.
const (
	MaxLineBytes   = 1 << 20 // largest request
	MaxConcurrent  = 16      // in-flight requests per connection
	MaxConnections = 32
)

// Error codes.
const (
	CodeParse          = "parse_error"
	CodeInvalidRequest = "invalid_request"
	CodeMethodNotFound = "method_not_found"
	CodeInvalidParams  = "invalid_argument"
	CodeNotFound       = "not_found"
	CodeConflict       = "conflict"
	CodeUnavailable    = "unavailable"
	CodeInternal       = "internal"
	CodeTooBusy        = "too_busy"
)

// Hello is the first line the server sends on every connection.
type Hello struct {
	Hello    string `json:"hello"`
	Protocol int    `json:"protocol"`
	Version  string `json:"version"`
	PID      int    `json:"pid"`
}

// Request is one call. ID may be any JSON number or string.
type Request struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

// Error is the error member of a response.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

// Response answers one request: exactly one of Result and Error is set.
type Response struct {
	ID     json.RawMessage `json:"id"`
	Result any             `json:"result,omitempty"`
	Error  *Error          `json:"error,omitempty"`
}
