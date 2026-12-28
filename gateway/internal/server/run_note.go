package server

// The run note tool (gateway_note, docs/design/productivity-area-plan.md, plan 12.3, D-145). A routine
// run's session gets one gateway-owned tool beside its proxy tools. It attaches a short plain-text
// note to an event or task that one of the run's own reads returned, and the note is shown as the assistant's. A note calls nothing
// upstream and changes no item. Rehearsals get no note tool: a note is kept, and a rehearsal keeps
// nothing it could show as a real run's.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/mapping"
	"acpcode/gateway/internal/proxy"
	"acpcode/gateway/internal/store"
)

const (
	noteToolName = "gateway_note"
	maxRunNotes  = 20      // notes one run may store
	maxNoteRunes = 200     // characters in one note
	maxSeenItems = 5000    // items one run remembers having read
	maxReadBytes = 1 << 20 // the proxy's result cap (NFR-19)
)

var noteToolDescription = "Attach a short note, as plain text, to one event or task that you read in this run. " +
	"The owner sees it as your note. Give itemKind and itemId exactly as the events or tasks read returned them. " +
	"If two servers returned the same id, also give server: the first part of the name of the tool that read it. " +
	"Nothing is changed in the item. " +
	"With kind \"missing\", say what preparation is missing for that item. " +
	"With kind \"proposal\", give proposalId (the id in your queued action's reply), a summary, and optionally " +
	"sourceRef and tentative, each an item you read in this run. Nothing is run or changed by a note."

// noteSchema is the tool's input schema. The keys are all optional at the schema level: the gateway
// checks which keys each kind needs. There is no server id in the schema: the agent is never told
// one, so the gateway takes it from what the run read.
var noteSchema = json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{` +
	`"kind":{"type":"string","enum":["note","missing","proposal"]},` +
	`"itemKind":{"type":"string","enum":["event","task"]},` +
	`"itemId":{"type":"string","minLength":1,"maxLength":1024},` +
	`"server":{"type":"string","maxLength":100},` +
	`"note":{"type":"string","minLength":1,"maxLength":200},` +
	`"proposalId":{"type":"string","minLength":1,"maxLength":64},` +
	`"summary":{"type":"string","minLength":1,"maxLength":200},` +
	`"sourceRef":{"$ref":"#/$defs/itemRef"},"tentative":{"$ref":"#/$defs/itemRef"}},` +
	`"$defs":{"itemRef":{"type":"object","additionalProperties":false,"required":["kind","itemId"],"properties":{` +
	`"kind":{"type":"string","enum":["event","task"]},"itemId":{"type":"string","minLength":1,"maxLength":1024},` +
	`"server":{"type":"string","maxLength":100}}}}}`)

// gatewayNoteArgs is the checked argument object of gateway_note.
type gatewayNoteArgs struct {
	Kind       string   `json:"kind"`
	ItemKind   string   `json:"itemKind"`
	ItemID     string   `json:"itemId"`
	Server     string   `json:"server"`
	Note       string   `json:"note"`
	ProposalID string   `json:"proposalId"`
	Summary    string   `json:"summary"`
	SourceRef  *itemRef `json:"sourceRef"`
	Tentative  *itemRef `json:"tentative"`
}

// itemRef names an item the run read: the same fields as an item note.
type itemRef struct {
	Kind   string `json:"kind"`
	ItemID string `json:"itemId"`
	Server string `json:"server"`
}

// runReads is what one run has read: the events and tasks in the results of its own calls of the
// mapped read tools. A note may name only these.
type runReads struct {
	mu   sync.Mutex
	seen map[returnedItem]string // to the server's name
}

type returnedItem struct{ serverID, kind, itemID string }

func (r *runReads) add(it returnedItem, serverName string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.seen == nil {
		r.seen = map[returnedItem]string{}
	}
	if len(r.seen) < maxSeenItems {
		r.seen[it] = serverName
	}
}

// servers returns the ids of the servers that returned the item to this run, kept to serverName
// when it is given.
func (r *runReads) servers(kind, itemID, serverName string) []string {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for it, name := range r.seen {
		if it.kind == kind && it.itemID == itemID && (serverName == "" || serverName == name) {
			out = append(out, it.serverID)
		}
	}
	return out
}

// recordingUpstream is a run's view of one server: it remembers which events and tasks a call of a
// mapped read tool returned. It changes neither the call nor the result.
type recordingUpstream struct {
	proxy.Upstream
	reads      *runReads
	serverID   string
	serverName string
	mapping    mapping.Mapping
}

func (u recordingUpstream) Call(ctx context.Context, name string, args json.RawMessage) (json.RawMessage, error) {
	res, err := u.Upstream.Call(ctx, name, args)
	if err != nil || len(res) > maxReadBytes { // the proxy does not pass a larger result to the agent
		return res, err
	}
	// A result that cannot be read as records records nothing.
	if r := u.mapping.Events; r != nil && r.Tool == name {
		list, _, perr := mapping.Events(*r, res, time.UTC)
		if perr == nil {
			for _, e := range list {
				u.reads.add(returnedItem{u.serverID, "event", e.ID}, u.serverName)
			}
		}
	}
	if r := u.mapping.Tasks; r != nil && r.Tool == name {
		list, _, perr := mapping.Tasks(*r, res, time.UTC)
		if perr == nil {
			for _, t := range list {
				u.reads.add(returnedItem{u.serverID, "task", t.ID}, u.serverName)
			}
		}
	}
	return res, err
}

// recordReads wraps the servers of a run that have a mapping, so reads is filled by the run's calls.
func (s *Server) recordReads(servers []proxy.Server, reads *runReads) {
	for i, srv := range servers {
		// The own list has no mapping: its tasks take no notes.
		if srv.Upstream == nil || srv.ID == ownServerID {
			continue
		}
		m, ok, err := mapping.Load(mapping.Dir(s.cfg.StateDir), srv.ID)
		if err != nil {
			s.audit.Log("store_error", audit.Fields{Reason: "run_note_mapping"})
		}
		if err != nil || !ok {
			continue // nothing of this server can be noted
		}
		servers[i].Upstream = recordingUpstream{Upstream: srv.Upstream, reads: reads, serverID: srv.ID, serverName: srv.Name, mapping: m}
	}
}

// Fixed refusal texts. They never repeat the arguments.
var (
	errNoteArgs     = errors.New("the note needs itemKind, itemId and note: nothing was stored")
	errNoteText     = errors.New("the note must be 1 to 200 characters of plain text: nothing was stored")
	errNoteItem     = errors.New("that item was not returned to this run: nothing was stored")
	errNoteTwice    = errors.New("two servers returned that id, so give server too: nothing was stored")
	errNoteFull     = errors.New("this run has reached its limit of notes: nothing was stored")
	errNoteProposal = errors.New("that proposal is not one of this run's: nothing was stored")
	errNoteClosed   = errors.New("that proposal is no longer pending: nothing was stored")
	errNoteNoted    = errors.New("that proposal already has its note: nothing was stored")
	noteStoredText  = "The note is stored and shown as your note. Nothing in the item has changed."
)

// noteCall stores one note for a run. It returns the text the agent is told, or a fixed refusal.
// It never calls upstream. The kind says what is noted: an ordinary note (the default), missing
// preparation for an item, or the summary of a stored proposal.
func (s *Server) noteCall(ctx context.Context, run runContext, raw json.RawMessage) (string, error) {
	var a gatewayNoteArgs
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&a); err != nil || dec.More() {
		s.audit.Log("run_note_refused", audit.Fields{Reason: "args"})
		return "", errNoteArgs
	}
	switch a.Kind {
	case "", "note", "missing":
		return s.noteItem(ctx, run, a)
	case "proposal":
		return s.noteProposal(ctx, run, a)
	default:
		s.audit.Log("run_note_refused", audit.Fields{Reason: "args"})
		return "", errNoteArgs
	}
}

// noteItem stores an ordinary note, or a missing-preparation note, on an item the run read.
func (s *Server) noteItem(ctx context.Context, run runContext, a gatewayNoteArgs) (string, error) {
	if a.ItemKind == "" || a.ItemID == "" || a.Note == "" || a.ProposalID != "" || a.Summary != "" || a.SourceRef != nil || a.Tentative != nil {
		s.audit.Log("run_note_refused", audit.Fields{Reason: "args"})
		return "", errNoteArgs
	}
	if !plainNote(a.Note) {
		s.audit.Log("run_note_refused", audit.Fields{Reason: "text"})
		return "", errNoteText
	}
	serverID, rerr := s.readBy(run, a.ItemKind, a.ItemID, a.Server)
	if rerr != nil {
		return "", rerr
	}
	flag := ""
	if a.Kind == "missing" {
		flag = store.FlagMissing
	}
	stored, err := s.store.AddRunNote(ctx, store.RunNote{
		RunID: run.RunID, RoutineID: run.RoutineID, ServerID: serverID, ItemKind: a.ItemKind,
		ItemID: a.ItemID, Note: a.Note, Created: time.Now().UTC().Format(time.RFC3339Nano), Flag: flag,
	}, maxRunNotes)
	if err != nil {
		s.audit.Log("store_error", audit.Fields{Reason: "run_note"})
		return "", errors.New("the note could not be stored: nothing was stored")
	}
	if !stored {
		s.audit.Log("run_note_refused", audit.Fields{Reason: "full"})
		return "", errNoteFull
	}
	s.noteChanged(changedItems) // Today, Upcoming and Tasks show the note under its item
	s.audit.Log("run_note", audit.Fields{Reason: "stored"})
	return noteStoredText, nil
}

// readBy returns the one server that returned the item to this run, or the refusal. It is the rule
// for every note: only an id the run's own reads returned.
func (s *Server) readBy(run runContext, kind, itemID, server string) (string, error) {
	servers := run.Reads.servers(kind, itemID, server)
	if len(servers) == 0 {
		s.audit.Log("run_note_refused", audit.Fields{Reason: "item"})
		return "", errNoteItem
	}
	if len(servers) > 1 {
		s.audit.Log("run_note_refused", audit.Fields{Reason: "ambiguous"})
		return "", errNoteTwice
	}
	return servers[0], nil
}

// noteProposal gives a pending proposal of this run its summary, and optionally the item it came
// from and the item it is about. Each item must be one the run read. The stored references carry
// the server the gateway found, never the one the agent wrote.
func (s *Server) noteProposal(ctx context.Context, run runContext, a gatewayNoteArgs) (string, error) {
	if a.ProposalID == "" || a.Summary == "" || a.ItemKind != "" || a.ItemID != "" || a.Note != "" || a.Server != "" {
		s.audit.Log("run_note_refused", audit.Fields{Reason: "args"})
		return "", errNoteArgs
	}
	if !plainNote(a.Summary) {
		s.audit.Log("run_note_refused", audit.Fields{Reason: "text"})
		return "", errNoteText
	}
	sourceRef, rerr := s.refJSON(run, a.SourceRef)
	if rerr != nil {
		return "", rerr
	}
	tentative, rerr := s.refJSON(run, a.Tentative)
	if rerr != nil {
		return "", rerr
	}
	err := s.store.AnnotateProposal(ctx, run.RunID, a.ProposalID, a.Summary, sourceRef, tentative, maxRunNotes)
	switch {
	case errors.Is(err, store.ErrNoProposal):
		s.audit.Log("run_note_refused", audit.Fields{Reason: "proposal"})
		return "", errNoteProposal
	case errors.Is(err, store.ErrNoteClosed):
		s.audit.Log("run_note_refused", audit.Fields{Reason: "closed"})
		return "", errNoteClosed
	case errors.Is(err, store.ErrAlreadyNoted):
		s.audit.Log("run_note_refused", audit.Fields{Reason: "noted"})
		return "", errNoteNoted
	case errors.Is(err, store.ErrNoteFull):
		s.audit.Log("run_note_refused", audit.Fields{Reason: "full"})
		return "", errNoteFull
	case err != nil:
		s.audit.Log("store_error", audit.Fields{Reason: "proposal_note"})
		return "", errors.New("the note could not be stored: nothing was stored")
	}
	s.noteChanged(changedProposals)
	s.audit.Log("run_note", audit.Fields{Reason: "proposal"})
	return noteStoredText, nil
}

// refJSON checks an item reference against the run's reads and returns the stored form, or "" when
// the reference is absent.
func (s *Server) refJSON(run runContext, ref *itemRef) (string, error) {
	if ref == nil {
		return "", nil
	}
	if (ref.Kind != "event" && ref.Kind != "task") || ref.ItemID == "" {
		s.audit.Log("run_note_refused", audit.Fields{Reason: "args"})
		return "", errNoteArgs
	}
	serverID, rerr := s.readBy(run, ref.Kind, ref.ItemID, ref.Server)
	if rerr != nil {
		return "", rerr
	}
	b, err := json.Marshal(map[string]string{"serverId": serverID, "kind": ref.Kind, "itemId": ref.ItemID})
	if err != nil {
		return "", errNoteArgs
	}
	return string(b), nil
}

// plainNote is 1 to maxNoteRunes characters of one line of plain text, not all spaces. It has no
// control character, no line or paragraph separator, and no format character (bidirectional
// controls, zero-width space, tags), which could make the note display as something else. The two
// joiners that emoji and some scripts need are allowed.
func plainNote(s string) bool {
	if !utf8.ValidString(s) || strings.TrimSpace(s) == "" || utf8.RuneCountInString(s) > maxNoteRunes {
		return false
	}
	for _, r := range s {
		if r == '\u200c' || r == '\u200d' {
			continue
		}
		if unicode.IsControl(r) || unicode.In(r, unicode.Zl, unicode.Zp, unicode.Cf, unicode.Bidi_Control) {
			return false
		}
	}
	return true
}

// attach gives a session's key one gateway-owned tool (proxy.AttachTool). Call it before the token is
// handed to the agent.
func (w *workspaceMCP) attach(key string, tool proxy.LocalTool, h proxy.LocalHandler) error {
	return w.proxy.AttachTool(key, tool, h)
}

// attachNoteTool gives a routine run's session the note tool, under the session's proxy key. A
// refusal (no live session for the key) is audited and the run goes on without the tool.
func (s *Server) attachNoteTool(key string, run runContext) {
	tool := proxy.LocalTool{Name: noteToolName, Description: noteToolDescription, InputSchema: noteSchema}
	err := s.wsMCP.attach(key, tool, func(ctx context.Context, args json.RawMessage) (string, error) {
		return s.noteCall(ctx, run, args)
	})
	if err != nil {
		s.audit.Log("run_note_unavailable", audit.Fields{Reason: "attach"})
	}
}

// noteOverlayName is the note tool as omp names it under the proxy.
const noteOverlayName = "mcp__gw_" + noteToolName

// noteOverlayNames adds the note tool to the names the overlay allows, once (overlay.Content
// refuses a repeat).
func noteOverlayNames(names []string) []string {
	if draftHasName(names, noteOverlayName) {
		return names
	}
	return append(names, noteOverlayName)
}

// assistantNotes returns the stored notes of the cache's events and tasks, keyed by server, kind and
// item id. For an item with more than one note, the newest wins.
func (s *Server) assistantNotes(ctx context.Context) (map[string]wireNote, error) {
	out := map[string]wireNote{}
	for _, kind := range []string{"event", "task"} {
		notes, err := s.store.ListRunNotes(ctx, "", kind)
		if err != nil {
			return nil, err
		}
		for _, n := range notes {
			if n.Flag != "" { // a missing-preparation note is not the item's note (schema 20)
				continue
			}
			out[noteKey(n.ServerID, n.ItemKind, n.ItemID)] = wireNote{Text: n.Note, RunID: n.RunID, Created: n.Created, By: "assistant"}
		}
	}
	return out, nil
}

// noteKey is the map key of one item's note.
func noteKey(serverID, kind, itemID string) string { return serverID + "\x00" + kind + "\x00" + itemID }

// wireNote is an assistant note as the phone reads it. By is always "assistant" (D-145).
type wireNote struct {
	Text    string `json:"text"`
	RunID   string `json:"runId"`
	Created string `json:"created"`
	By      string `json:"by"`
}
