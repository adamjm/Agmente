// Payload building (PLAN 3.10, FR-23, NFR-11, D-038). Delivery is in apns.go.
//
// A payload holds the project name, the session id and the event type, and nothing else. The
// builder has no parameter for a prompt, a title or tool output, so none can reach a payload.
//
// The exception is an approval, which carries a short summary of the tool call (D-111, amends
// D-038 and NFR-11 for approvals only). It is built by BuildApproval in approval.go.
package push

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// MaxBytes is NFR-11: a payload is at most 256 bytes.
const MaxBytes = 256

// Event is what happened.
type Event string

const (
	TurnEnded      Event = "turn_ended"
	ApprovalNeeded Event = "approval_needed"
	SessionFailed  Event = "session_failed"
)

var bodies = map[Event]string{
	TurnEnded:     "Turn finished",
	SessionFailed: "Session failed",
}

// ErrTooLong means the session id is too long for the payload's size limit.
var ErrTooLong = errors.New("push payload is too long for its size limit")

type alert struct {
	Title string `json:"title"`
	Body  string `json:"body"`
}

type aps struct {
	Alert    alert  `json:"alert"`
	Sound    string `json:"sound"`
	Category string `json:"category,omitempty"`
	ThreadID string `json:"thread-id"`
}

type payload struct {
	Aps       aps    `json:"aps"`
	SessionID string `json:"sessionId"`
	Event     Event  `json:"event"`
}

// Build returns the JSON payload for turn_ended or session_failed. The project name is shown as the
// title: control characters are removed, and it is cut on a character boundary, with an ellipsis,
// until the whole payload fits. An unknown event, an approval (use BuildApproval), or an empty or
// oversized session id is an error.
func Build(event Event, projectName, sessionID string) ([]byte, error) {
	body, ok := bodies[event]
	if !ok {
		if event == ApprovalNeeded {
			return nil, errors.New("an approval is built by BuildApproval")
		}
		return nil, errors.New("unknown push event")
	}
	if sessionID == "" || !utf8.ValidString(sessionID) {
		return nil, errors.New("invalid session id")
	}
	name := clean(projectName)
	if name == "" {
		name = "ACP Code"
	}
	p := payload{Aps: aps{Alert: alert{Body: body}, Sound: "default", ThreadID: sessionID}, SessionID: sessionID, Event: event}
	for {
		p.Aps.Alert.Title = name
		out, err := encode(p)
		if err != nil {
			return nil, err
		}
		if len(out) <= MaxBytes {
			return out, nil
		}
		if name == "…" {
			return nil, ErrTooLong
		}
		name = shorten(name)
	}
}

// encode marshals without HTML escaping (json.Marshal would turn < > & into < and grow it).
func encode(p payload) ([]byte, error) {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(p); err != nil {
		return nil, err
	}
	return []byte(strings.TrimSuffix(b.String(), "\n")), nil
}

// clean drops control and format characters (newlines, bidi overrides) and trims spaces.
func clean(s string) string {
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "")
	}
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, s)
	return strings.TrimSpace(s)
}

// shorten removes the last character before a trailing ellipsis, and adds the ellipsis.
func shorten(s string) string {
	s = strings.TrimSuffix(s, "…")
	_, size := utf8.DecodeLastRuneInString(s)
	s = strings.TrimSpace(s[:len(s)-size])
	if s == "" {
		return "…"
	}
	return s + "…"
}

// Run events (D-149, D-169): a routine run that needs the owner, a run that did not run, or a
// routine slot that was missed. They have no routine name, no subject, no address and no content.
// The title is the fixed word "Assistant".
const (
	ActionsWaiting Event = "actions_waiting"
	RunFailed      Event = "run_failed"
	RunMissed      Event = "run_missed"
)

// runTitle is the fixed title of a run push.
const runTitle = "Assistant"

// BuildRun returns the payload for actions_waiting (with the count of stored actions, at least 1),
// run_failed or run_missed. The body is fixed text, and the count is a number, so no other input can
// reach the payload. Every other event is an error.
func BuildRun(event Event, pending int) ([]byte, error) {
	var body string
	switch event {
	case ActionsWaiting:
		if pending < 1 {
			return nil, errors.New("actions_waiting needs at least one action")
		}
		if pending == 1 {
			body = "1 action needs approval"
		} else {
			body = fmt.Sprintf("%d actions need approval", pending)
		}
	case RunFailed:
		body = "Routine didn't run"
	case RunMissed:
		body = "A routine missed its time"
	default:
		return nil, errors.New("unknown run event")
	}
	p := runPayload{Aps: aps{Alert: alert{Title: runTitle, Body: body}, Sound: "default", ThreadID: "assistant"}, Event: event}
	out, err := encodeRun(p)
	if err != nil {
		return nil, err
	}
	if len(out) > MaxBytes {
		return nil, ErrTooLong
	}
	return out, nil
}

// runPayload is a run event's payload: no session id, because a run's session is not shown on the
// lock screen.
type runPayload struct {
	Aps   aps   `json:"aps"`
	Event Event `json:"event"`
}

func encodeRun(p runPayload) ([]byte, error) {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(p); err != nil {
		return nil, err
	}
	return []byte(strings.TrimSuffix(b.String(), "\n")), nil
}
