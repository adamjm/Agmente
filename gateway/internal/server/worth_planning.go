package server

// Missing preparation and "Worth planning now" (docs/design/productivity-area-plan.md, sections 6.1,
// 6.2 and 6.17). A routine run's gateway_note with kind "missing" says what preparation an item still
// needs. The phone shows it as the assistant's note, never as the item's own text. The gateway does
// not infer missing preparation: only a stored note counts. Nothing here calls upstream.

import (
	"context"
	"time"

	"acpcode/gateway/internal/agenda"
	"acpcode/gateway/internal/store"
)

// flagMissingPreparation is the wire flag an item carries when a missing-preparation note is stored.
const flagMissingPreparation = "missing_preparation"

// maxWorthPlanning is the most entries "Worth planning now" holds (design 6.17).
const maxWorthPlanning = 5

// missingNotes returns the newest missing-preparation note of each event and task, keyed as noteKey.
// Ordinary notes are left out (assistantNotes returns those).
func (s *Server) missingNotes(ctx context.Context) (map[string]wireNote, error) {
	out := map[string]wireNote{}
	for _, kind := range []string{"event", "task"} {
		notes, err := s.store.ListRunNotes(ctx, "", kind)
		if err != nil {
			return nil, err
		}
		for _, n := range notes {
			if n.Flag != store.FlagMissing {
				continue
			}
			out[noteKey(n.ServerID, n.ItemKind, n.ItemID)] = wireNote{Text: n.Note, RunID: n.RunID, Created: n.Created, By: "assistant"}
		}
	}
	return out, nil
}

// markMissing sets missingPreparation and the flag on each event and task that has a stored
// missing-preparation note. The slices are changed in place; other fields are untouched.
func markMissing(events []wireEvent, tasks []wireTask, missing map[string]wireNote) {
	for i := range events {
		if n, ok := missing[noteKey(events[i].ServerID, "event", events[i].ID)]; ok {
			n := n
			events[i].MissingPreparation = &n
			events[i].Flags = appendFlag(events[i].Flags, flagMissingPreparation)
		}
	}
	for i := range tasks {
		if n, ok := missing[noteKey(tasks[i].ServerID, "task", tasks[i].ID)]; ok {
			n := n
			tasks[i].MissingPreparation = &n
			tasks[i].Flags = appendFlag(tasks[i].Flags, flagMissingPreparation)
		}
	}
}

// appendFlag adds flag to a copy of flags, so a flag list shared with the agenda is not changed.
func appendFlag(flags []string, flag string) []string {
	out := make([]string, 0, len(flags)+1)
	out = append(out, flags...)
	return append(out, flag)
}

// wirePlanItem is one entry of "Worth planning now". Kind is always "task": only a task can be
// planned (productivity/plan). Reason is "missing_preparation" or "no_time_set_aside".
type wirePlanItem struct {
	Kind          string    `json:"kind"`
	ServerID      string    `json:"serverId"`
	ItemID        string    `json:"itemId"`
	Title         string    `json:"title"`
	Due           string    `json:"due,omitempty"`
	Reason        string    `json:"reason"`
	AssistantNote *wireNote `json:"assistantNote,omitempty"`
}

// worthPlanning lists, in the given order, the tasks that have a missing-preparation note (shown as
// the note) or the no_time flag. A task with both is listed once, as missing_preparation. At most
// maxWorthPlanning entries.
func worthPlanning(tasks []agenda.Task, missing map[string]wireNote) []wirePlanItem {
	out := []wirePlanItem{}
	for _, t := range tasks {
		if len(out) == maxWorthPlanning {
			break
		}
		item := wirePlanItem{Kind: "task", ServerID: t.ServerID, ItemID: t.ID, Title: t.Title}
		if t.Due != nil {
			if t.DueAllDay {
				item.Due = t.Due.Format("2006-01-02")
			} else {
				item.Due = t.Due.Format(time.RFC3339)
			}
		}
		if n, ok := missing[noteKey(t.ServerID, "task", t.ID)]; ok {
			n := n
			item.Reason, item.AssistantNote = flagMissingPreparation, &n
		} else if hasNoTime(t.Flags) {
			item.Reason = "no_time_set_aside"
		} else {
			continue
		}
		out = append(out, item)
	}
	return out
}

func hasNoTime(flags []string) bool {
	for _, f := range flags {
		if f == "no_time" {
			return true
		}
	}
	return false
}
