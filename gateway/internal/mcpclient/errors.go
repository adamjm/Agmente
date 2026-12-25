// Package mcpclient is a small MCP client for the gateway's own MCP servers (D-147, FR-42 family).
// It speaks streamable HTTP and newline-delimited stdio. It never chooses how a stdio server is
// started: the caller passes a Launcher, so the server package can wrap the process in srt or not.
// Every failure is one of a fixed set of kinds. Server text, URLs, headers and secrets never reach
// an error message.
package mcpclient

import "fmt"

// Kind is the fixed category of a failure.
type Kind int

const (
	KindTooLarge     Kind = iota + 1 // a message or a tool list over the size limit
	KindTimeout                      // the server did not answer within the call timeout
	KindCanceled                     // the caller cancelled the call
	KindProtocol                     // the server broke the protocol or sent an unexpected shape
	KindServer                       // the server answered with a JSON-RPC error (its text is dropped)
	KindTooManyTools                 // the server lists more tools than the limit
	KindTransport                    // the server could not be reached or started
	KindHTTP                         // the HTTP server answered with a status that is not 2xx
	KindClosed                       // the client is closed, or a stdio server died earlier
	KindToolChanged                  // an agent's tool no longer matches the code that was imported and checked
)

// Error is a failure of the client. Code is set for KindServer (a JSON-RPC code) and KindHTTP (the
// HTTP status). Use errors.Is with the sentinel values to test a kind.
type Error struct {
	Kind Kind
	Code int
}

var (
	ErrTooLarge     = &Error{Kind: KindTooLarge}
	ErrTimeout      = &Error{Kind: KindTimeout}
	ErrCanceled     = &Error{Kind: KindCanceled}
	ErrProtocol     = &Error{Kind: KindProtocol}
	ErrServer       = &Error{Kind: KindServer}
	ErrTooManyTools = &Error{Kind: KindTooManyTools}
	ErrTransport    = &Error{Kind: KindTransport}
	ErrClosed       = &Error{Kind: KindClosed}
	ErrToolChanged  = &Error{Kind: KindToolChanged}
)

// Is matches on the kind, so an error with a code still matches its sentinel.
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	return ok && t.Kind == e.Kind
}

func (e *Error) Error() string {
	switch e.Kind {
	case KindTooLarge:
		return "the MCP server sent a message over the size limit"
	case KindTimeout:
		return "the MCP server did not answer in time"
	case KindCanceled:
		return "the MCP request was cancelled"
	case KindProtocol:
		return "the MCP server broke the protocol"
	case KindServer:
		return fmt.Sprintf("the MCP server returned an error (code %d)", e.Code)
	case KindTooManyTools:
		return "the MCP server lists more tools than the limit"
	case KindTransport:
		return "the MCP server could not be reached or started"
	case KindHTTP:
		return fmt.Sprintf("the MCP server answered HTTP %d", e.Code)
	case KindClosed:
		return "the MCP connection is closed"
	case KindToolChanged:
		return "tool_changed"
	}
	return "MCP error"
}
