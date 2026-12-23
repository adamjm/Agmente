package routines

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// DraftInstructionsHeader is written above a drafted routine's instructions (design
// routine-model-draft section 5). The size cap counts it.
const DraftInstructionsHeader = "A model drafted these instructions. Anything that would change data is held or limited by the gateway's rules."

// DraftArgs is the checked argument set of the model's gateway_draft_routine call.
// Skill is "" when the call left it out. Servers is nil when the call left it out, and
// otherwise holds only names the owner chose.
type DraftArgs struct {
	Name         string
	Schedule     ScheduleSpec
	Instructions string
	Skill        string
	Servers      []string
}

// ValidateDraftArgs checks the raw arguments of gateway_draft_routine. Any key other than
// name, schedule, instructions, skill and servers is refused, and so is a repeated key,
// a value that is not an object, and a null where a value is expected. chosen is the
// server names the owner picked for the draft; servers may name only those, each once.
// An error names the field and the rule, never the value.
func ValidateDraftArgs(raw []byte, chosen []string) (DraftArgs, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return DraftArgs{}, errors.New("arguments: must be an object")
	}
	var in struct {
		Name         json.RawMessage `json:"name"`
		Schedule     json.RawMessage `json:"schedule"`
		Instructions json.RawMessage `json:"instructions"`
		Skill        json.RawMessage `json:"skill"`
		Servers      json.RawMessage `json:"servers"`
	}
	if err := strictDecode(trimmed, &in, "name", "schedule", "instructions", "skill", "servers"); err != nil {
		return DraftArgs{}, draftKeyError(trimmed, "arguments", err, "name", "schedule", "instructions", "skill", "servers")
	}
	var out DraftArgs

	if !present(in.Name) {
		return DraftArgs{}, errors.New("name: required")
	}
	if err := decodeString("name", in.Name, &out.Name); err != nil {
		return DraftArgs{}, err
	}
	if err := ValidateName(out.Name); err != nil {
		return DraftArgs{}, err
	}

	if !present(in.Schedule) {
		return DraftArgs{}, errors.New("schedule: required")
	}
	if err := checkDraftSchedule(in.Schedule); err != nil {
		return DraftArgs{}, err
	}
	sched, err := ParseSchedule(in.Schedule)
	if err != nil {
		return DraftArgs{}, err
	}
	out.Schedule = sched

	if !present(in.Instructions) {
		return DraftArgs{}, errors.New("instructions: required")
	}
	if err := decodeString("instructions", in.Instructions, &out.Instructions); err != nil {
		return DraftArgs{}, err
	}
	if err := validDraftText("instructions", out.Instructions); err != nil {
		return DraftArgs{}, err
	}
	if n := len(DraftInstructionsHeader) + 2 + len(out.Instructions); n > MaxFileBytes {
		return DraftArgs{}, fmt.Errorf("instructions: header and text at most %d bytes", MaxFileBytes)
	}

	if len(in.Skill) > 0 {
		if err := decodeString("skill", in.Skill, &out.Skill); err != nil {
			return DraftArgs{}, err
		}
		if err := validDraftText("skill", out.Skill); err != nil {
			return DraftArgs{}, err
		}
		if len(out.Skill) > MaxFileBytes {
			return DraftArgs{}, fmt.Errorf("skill: at most %d bytes", MaxFileBytes)
		}
	}

	if len(in.Servers) > 0 {
		var servers []string
		if err := decodeStrings("servers", in.Servers, &servers); err != nil {
			return DraftArgs{}, err
		}
		out.Servers = []string{}
		seen := map[string]bool{}
		for _, s := range servers {
			if !slices.Contains(chosen, s) {
				return DraftArgs{}, errors.New("servers: each name must be a server the owner chose")
			}
			if seen[s] {
				return DraftArgs{}, errors.New("servers: a name is listed twice")
			}
			seen[s] = true
			out.Servers = append(out.Servers, s)
		}
	}
	return out, nil
}

// draftKeyError says what is wrong with an object's keys. It names only keys from allowed: any
// other key is the model's own text and is not repeated back. fallback is the decoder's error.
func draftKeyError(raw []byte, field string, fallback error, allowed ...string) error {
	only := fmt.Errorf("%s: only the keys %s are allowed", field, strings.Join(allowed, ", "))
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return fmt.Errorf("%s: must be an object", field)
	}
	seen := map[string]bool{}
	for dec.More() {
		tok, err := dec.Token()
		key, ok := tok.(string)
		var skip json.RawMessage
		if err != nil || !ok {
			break
		}
		if !slices.Contains(allowed, key) {
			return only
		}
		if seen[key] {
			return fmt.Errorf("%s: given twice", key)
		}
		seen[key] = true
		if dec.Decode(&skip) != nil {
			break
		}
	}
	return fmt.Errorf("%s: %w", field, fallback)
}

// checkDraftSchedule names the part of the schedule that has the wrong keys or the wrong type.
func checkDraftSchedule(raw json.RawMessage) error {
	var in struct {
		Days  json.RawMessage `json:"days"`
		Times json.RawMessage `json:"times"`
	}
	if err := strictDecode(raw, &in, "days", "times"); err != nil {
		return draftKeyError(raw, "schedule", err, "days", "times")
	}
	var days []int
	if len(in.Days) > 0 && json.Unmarshal(in.Days, &days) != nil {
		return errors.New("schedule.days: must be a list of whole numbers")
	}
	var times []string
	if len(in.Times) > 0 && json.Unmarshal(in.Times, &times) != nil {
		return errors.New("schedule.times: must be a list of times")
	}
	return nil
}

// present reports whether a field was given with a value other than null.
func present(raw json.RawMessage) bool {
	t := bytes.TrimSpace(raw)
	return len(t) > 0 && string(t) != "null"
}

func decodeString(field string, raw json.RawMessage, dst *string) error {
	if !present(raw) {
		return fmt.Errorf("%s: must be a string", field)
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return fmt.Errorf("%s: must be a string", field)
	}
	return nil
}

func decodeStrings(field string, raw json.RawMessage, dst *[]string) error {
	if !present(raw) {
		return fmt.Errorf("%s: must be a list of strings", field)
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return fmt.Errorf("%s: must be a list of strings", field)
	}
	return nil
}

// validDraftText checks text from the model: not blank, valid UTF-8, and no control
// characters except newline and tab.
func validDraftText(field, s string) error {
	if strings.TrimSpace(s) == "" {
		return fmt.Errorf("%s: required", field)
	}
	if !utf8.ValidString(s) {
		return fmt.Errorf("%s: must be valid UTF-8", field)
	}
	for _, r := range s {
		if r == '\n' || r == '\t' {
			continue
		}
		if unicode.IsControl(r) {
			return fmt.Errorf("%s: no control characters", field)
		}
	}
	return nil
}
