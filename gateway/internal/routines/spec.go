// Package routines holds the pure and file-level parts of a routine: its
// schedule, limits and narrowing as the owner writes them, the versioned
// agent.md and SKILL.md files, the built-in templates, and the text of a
// run's first prompt. It does not run anything (D-143, D-144). A routine
// holds no permission: its narrowing can only tighten a tool rule
// (FR-60, D-140).
package routines

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"acpcode/gateway/internal/schedule"
	"acpcode/gateway/internal/toolrules"
)

// Size caps. MaxFileBytes is per file (plan 4.3). The name and description
// caps are this package's choice and are checked here.
const (
	MaxFileBytes        = 64 << 10
	MaxNameBytes        = 120
	MaxDescriptionBytes = 16 << 10
	MaxNarrowEntries    = 256
	MaxToolNameBytes    = 200
)

// Narrowing values. A routine may only tighten a tool rule, so it may say
// asks or off, never runs.
const (
	NarrowAsks = "asks"
	NarrowOff  = "off"
)

// ErrWidens is returned when a narrowing would loosen a tool's rule.
var ErrWidens = errors.New("widens_rules")

// ErrUnknownTool is returned when a narrowing names a tool the list does not hold.
var ErrUnknownTool = errors.New("unknown_tool")

// ScheduleSpec is the owner's schedule (D-169). Days and times are a weekly schedule, the only kind
// before D-169, and its JSON is unchanged. The other kinds use the keys ParseSchedule lists for them.
// Times are HH:MM in the routine's own time zone (stored separately).
type ScheduleSpec struct {
	Days         []int    `json:"days,omitempty"`
	Times        []string `json:"times,omitempty"`
	Kind         string   `json:"kind,omitempty"`
	EveryMinutes int      `json:"everyMinutes,omitempty"`
	From         string   `json:"from,omitempty"`
	To           string   `json:"to,omitempty"`
	MonthDays    []int    `json:"monthDays,omitempty"`
	Date         string   `json:"date,omitempty"`
	Time         string   `json:"time,omitempty"`
}

// scheduleKeys are every key a schedule may hold, and the keys each kind uses. A weekly schedule
// is one with no kind.
var (
	scheduleKeys = []string{"days", "times", "kind", "everyMinutes", "from", "to", "monthDays", "date", "time"}
	kindKeys     = map[string][]string{
		schedule.KindInterval: {"days", "kind", "everyMinutes", "from", "to"},
		schedule.KindMonthly:  {"kind", "monthDays", "times"},
		schedule.KindOnce:     {"kind", "date", "time"},
	}
)

// ParseSchedule decodes and checks a schedule. Unknown keys, a key that another kind uses, trailing
// data, and every rule of schedule.Validate are refused. The result is the normal form: a weekly
// schedule has no kind, and days and times are sorted.
func ParseSchedule(raw []byte) (ScheduleSpec, error) {
	var s ScheduleSpec
	if err := strictDecode(raw, &s, scheduleKeys...); err != nil {
		return ScheduleSpec{}, fmt.Errorf("schedule: %w", err)
	}
	if err := checkKindKeys(s); err != nil {
		return ScheduleSpec{}, err
	}
	in := schedule.Schedule{
		Kind: s.Kind, Days: s.Days, Times: s.Times, Every: s.EveryMinutes, From: s.From, To: s.To,
		MonthDays: s.MonthDays, Date: s.Date, Location: time.UTC,
	}
	if s.Kind == schedule.KindOnce {
		in.Times = []string{s.Time}
	}
	// schedule.NewOf owns the rules. A fixed zone stands in for the routine's own zone, which is
	// checked where it is stored.
	checked, err := schedule.NewOf(in)
	if err != nil {
		return ScheduleSpec{}, err
	}
	return specOf(checked), nil
}

// checkKindKeys refuses a key the schedule's kind does not use. The check reads the set fields, so
// an empty list counts as absent.
func checkKindKeys(s ScheduleSpec) error {
	allowed, ok := kindKeys[s.Kind]
	if !ok {
		allowed = []string{"days", "times"} // weekly, and an unknown kind (refused by schedule.Validate)
	}
	present := map[string]bool{
		"days": len(s.Days) > 0, "times": len(s.Times) > 0, "everyMinutes": s.EveryMinutes != 0,
		"from": s.From != "", "to": s.To != "", "monthDays": len(s.MonthDays) > 0,
		"date": s.Date != "", "time": s.Time != "",
	}
	for _, key := range scheduleKeys {
		if present[key] && !slices.Contains(allowed, key) && key != "kind" {
			return fmt.Errorf("schedule: %s is not a key of the %s schedule", key, kindName(s.Kind))
		}
	}
	return nil
}

func kindName(kind string) string {
	if kind == "" {
		return schedule.KindWeekly
	}
	return kind
}

// specOf is a checked schedule as the normal form of ScheduleSpec.
func specOf(c schedule.Schedule) ScheduleSpec {
	switch c.Kind {
	case schedule.KindInterval:
		return ScheduleSpec{Kind: c.Kind, Days: c.Days, EveryMinutes: c.Every, From: c.From, To: c.To}
	case schedule.KindMonthly:
		return ScheduleSpec{Kind: c.Kind, MonthDays: c.MonthDays, Times: c.Times}
	case schedule.KindOnce:
		return ScheduleSpec{Kind: c.Kind, Date: c.Date, Time: c.Times[0]}
	}
	return ScheduleSpec{Days: c.Days, Times: c.Times}
}

// Build turns the schedule into a checked schedule in the routine's zone.
func (s ScheduleSpec) Build(loc *time.Location) (schedule.Schedule, error) {
	in := schedule.Schedule{
		Kind: s.Kind, Days: s.Days, Times: s.Times, Every: s.EveryMinutes, From: s.From, To: s.To,
		MonthDays: s.MonthDays, Date: s.Date, Location: loc,
	}
	if s.Kind == schedule.KindOnce {
		in.Times = []string{s.Time}
	}
	return schedule.NewOf(in)
}

// LimitsSpec bounds a run and its stored actions (D-148, plan 6.10).
type LimitsSpec struct {
	ExpiryHours int `json:"expiryHours"` // how long an unanswered action waits, 1 to 48
	RunMinutes  int `json:"runMinutes"`  // the run's time limit, 1 to 60
	MaxActions  int `json:"maxActions"`  // stored actions plus Runs writes in one run, 1 to 20
}

// DefaultLimits returns the defaults: 12 hours, 10 minutes, 15 actions.
func DefaultLimits() LimitsSpec {
	return LimitsSpec{ExpiryHours: 12, RunMinutes: 10, MaxActions: 15}
}

// ParseLimits decodes limits. Absent keys take the defaults; empty input or
// null gives the defaults. Unknown keys and out-of-range values are refused.
func ParseLimits(raw []byte) (LimitsSpec, error) {
	d := DefaultLimits()
	if len(bytes.TrimSpace(raw)) == 0 || string(bytes.TrimSpace(raw)) == "null" {
		return d, nil
	}
	var in struct {
		ExpiryHours *int `json:"expiryHours"`
		RunMinutes  *int `json:"runMinutes"`
		MaxActions  *int `json:"maxActions"`
	}
	if err := strictDecode(raw, &in, "expiryHours", "runMinutes", "maxActions"); err != nil {
		return LimitsSpec{}, fmt.Errorf("limits: %w", err)
	}
	if in.ExpiryHours != nil {
		d.ExpiryHours = *in.ExpiryHours
	}
	if in.RunMinutes != nil {
		d.RunMinutes = *in.RunMinutes
	}
	if in.MaxActions != nil {
		d.MaxActions = *in.MaxActions
	}
	if err := between("limits.expiryHours", d.ExpiryHours, 1, 48); err != nil {
		return LimitsSpec{}, err
	}
	if err := between("limits.runMinutes", d.RunMinutes, 1, 60); err != nil {
		return LimitsSpec{}, err
	}
	if err := between("limits.maxActions", d.MaxActions, 1, 20); err != nil {
		return LimitsSpec{}, err
	}
	return d, nil
}

func between(field string, v, lo, hi int) error {
	if v < lo || v > hi {
		return fmt.Errorf("%s: must be from %d to %d", field, lo, hi)
	}
	return nil
}

var (
	serverKeyRE = regexp.MustCompile(`^[0-9a-f]{32}$`)
)

// ParseNarrow decodes a routine's narrowing: a map from "<serverId>/<tool>"
// to "asks" or "off". Absent or empty input is no narrowing. A value of
// "runs" is refused: a narrowing never loosens a rule.
func ParseNarrow(raw []byte) (map[string]string, error) {
	out := map[string]string{}
	if len(bytes.TrimSpace(raw)) == 0 || string(bytes.TrimSpace(raw)) == "null" {
		return out, nil
	}
	var in map[string]json.RawMessage
	if err := strictDecode(raw, &in); err != nil {
		return nil, fmt.Errorf("narrow: %w", err)
	}
	if len(in) > MaxNarrowEntries {
		return nil, fmt.Errorf("narrow: at most %d entries", MaxNarrowEntries)
	}
	for key, rawVal := range in {
		if err := validNarrowKey(key); err != nil {
			return nil, err
		}
		var v string
		if err := json.Unmarshal(rawVal, &v); err != nil {
			return nil, fmt.Errorf("narrow: each value must be a string")
		}
		if v != NarrowAsks && v != NarrowOff {
			return nil, fmt.Errorf("narrow: each value must be %q or %q", NarrowAsks, NarrowOff)
		}
		out[key] = v
	}
	return out, nil
}

func validNarrowKey(key string) error {
	i := strings.IndexByte(key, '/')
	if i < 0 {
		return errors.New("narrow: each key must be <serverId>/<tool>")
	}
	server, tool := key[:i], key[i+1:]
	if !serverKeyRE.MatchString(server) {
		return errors.New("narrow: the server id must be 32 lowercase hex digits")
	}
	if tool == "" || len(tool) > MaxToolNameBytes || strings.Contains(tool, "/") || !utf8.ValidString(tool) {
		return errors.New("narrow: the tool name is empty, too long or has a slash")
	}
	for _, r := range tool {
		if unicode.IsControl(r) {
			return errors.New("narrow: the tool name has a control character")
		}
	}
	return nil
}

// strictness orders narrowing values: no entry is the tool's own rule, asks
// is stricter, off strictest. A narrowing may only raise this number.
func strictness(v string) int {
	switch v {
	case NarrowAsks:
		return 1
	case NarrowOff:
		return 2
	default:
		return 0
	}
}

// Widens returns the keys whose narrowing is looser in next than in old,
// sorted. A key missing from next counts as no narrowing, so dropping one is
// a widening. A new key is a tightening and is never reported. A save that
// returns a non-empty list must be refused (FR-60).
func Widens(old, next map[string]string) []string {
	var out []string
	for key, ov := range old {
		if strictness(next[key]) < strictness(ov) {
			out = append(out, key)
		}
	}
	sort.Strings(out)
	return out
}

// WidensTools checks a narrowing against the tool list. Each key must name a
// listed tool, and each value must not loosen that tool's effective rule
// (toolrules.ValidateNarrow). It returns ErrWidens or ErrUnknownTool, with the
// key in the message, never a rule's internals.
func WidensTools(narrow map[string]string, tools []toolrules.Tool) error {
	for key, v := range narrow {
		var found *toolrules.Tool
		for i := range tools {
			t := &tools[i]
			if t.ServerID+"/"+t.Name == key {
				found = t
				break
			}
		}
		if found == nil {
			return fmt.Errorf("%w: %s", ErrUnknownTool, key)
		}
		if err := toolrules.ValidateNarrow(*found, toolrules.Rule(v)); err != nil {
			return fmt.Errorf("%w: %s", ErrWidens, key)
		}
	}
	return nil
}

// ValidateName checks a routine's name: not blank, at most MaxNameBytes, valid
// UTF-8, no control characters.
func ValidateName(name string) error {
	if strings.TrimSpace(name) == "" {
		return errors.New("name: required")
	}
	if len(name) > MaxNameBytes {
		return fmt.Errorf("name: at most %d bytes", MaxNameBytes)
	}
	if !utf8.ValidString(name) {
		return errors.New("name: must be valid UTF-8")
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return errors.New("name: no control characters")
		}
	}
	return nil
}

// ValidateDescription checks a description: at most MaxDescriptionBytes, valid
// UTF-8, and no control characters except line breaks and tabs.
func ValidateDescription(desc string) error {
	if len(desc) > MaxDescriptionBytes {
		return fmt.Errorf("description: at most %d bytes", MaxDescriptionBytes)
	}
	if !utf8.ValidString(desc) {
		return errors.New("description: must be valid UTF-8")
	}
	for _, r := range desc {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return errors.New("description: no control characters")
		}
	}
	return nil
}

// strictDecode decodes one JSON value into v. Unknown keys are refused and
// nothing may follow the value. The decoder alone takes the last of two equal
// keys and matches field names in any case, so both are checked first: keys,
// when given, are the only names an object may use, spelled exactly.
func strictDecode(raw []byte, v any, keys ...string) error {
	if err := checkKeys(raw, keys); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		if errors.Is(err, io.EOF) {
			return errors.New("missing value")
		}
		return errors.New("not valid JSON for this field set")
	}
	if dec.More() {
		return errors.New("trailing data after the value")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("trailing data after the value")
	}
	return nil
}

// checkKeys refuses a repeated key in the top object, and a key outside allowed
// when allowed is given. Other faults in the JSON are left to the decoder.
func checkKeys(raw []byte, allowed []string) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil
	}
	seen := map[string]bool{}
	for dec.More() {
		tok, err := dec.Token()
		key, ok := tok.(string)
		if err != nil || !ok {
			return nil
		}
		if seen[key] {
			return errors.New("a key is repeated")
		}
		seen[key] = true
		if len(allowed) > 0 && !slices.Contains(allowed, key) {
			return errors.New("not valid JSON for this field set")
		}
		var skip json.RawMessage
		if dec.Decode(&skip) != nil {
			return nil
		}
	}
	return nil
}
