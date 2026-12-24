package server

// The Later section of productivity/tasks pages by cursor (design 6.5, plan 13.3): 20 a page, when a
// cursor member is sent ("" for the first page), and an invalid cursor is refused before any read.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"acpcode/gateway/internal/mcpclient"
	"acpcode/gateway/internal/store"
)

// seedLater puts n open tasks with no due date in the cache, so they all fall in Later.
func (f *agendaFixture) seedLater(t *testing.T, n int) {
	t.Helper()
	ctx := context.Background()
	at := f.now.UTC().Format("2006-01-02T15:04:05Z")
	items := make([]store.Item, 0, n)
	for i := 0; i < n; i++ {
		items = append(items, store.Item{ServerID: agendaServer, Kind: "task", ItemID: fmt.Sprintf("t%03d", i),
			Data: fmt.Sprintf(`{"ID":"t%03d","Title":"Task %03d"}`, i, i)})
	}
	if err := f.st.ReplaceItems(ctx, store.ItemSource{ServerID: agendaServer, Kind: "task", FetchedAt: at, Checked: at, OK: true}, items); err != nil {
		t.Fatal(err)
	}
}

type pageWire struct {
	OpenCount int `json:"openCount"`
	Sections  []struct {
		ID    string `json:"id"`
		Total int    `json:"total"`
		Tasks []struct {
			ID string `json:"id"`
		} `json:"tasks"`
	} `json:"sections"`
	NextCursor string `json:"nextCursor"`
}

func laterOf(t *testing.T, res any) (pageWire, []string) {
	t.Helper()
	raw, _ := json.Marshal(res)
	var w pageWire
	if err := json.Unmarshal(raw, &w); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, s := range w.Sections {
		if s.ID == "later" {
			for _, tk := range s.Tasks {
				ids = append(ids, tk.ID)
			}
			if s.Total != 45 {
				t.Fatalf("later total = %d, want 45 (the total is not paged)", s.Total)
			}
		}
	}
	return w, ids
}

func TestTasksLaterPagesByCursor(t *testing.T) {
	f := newAgendaFixture(t)
	m := agendaMapping()
	f.serve(agendaServer, []mcpclient.Tool{tool("list_tasks")}, readRules, &m)
	f.seedLater(t, 45)
	ctx := context.Background()

	// A client that does not page gets every task.
	res, rerr := f.s.agendaTasks(ctx, nil)
	if rerr != nil {
		t.Fatalf("whole: %+v", rerr)
	}
	if w, ids := laterOf(t, res); len(ids) != 45 || w.NextCursor != "" {
		t.Fatalf("with no cursor: %d tasks, next %q", len(ids), w.NextCursor)
	}

	res, rerr = f.s.agendaTasks(ctx, parseJSON(t, `{"cursor":""}`))
	if rerr != nil {
		t.Fatalf("first page: %+v", rerr)
	}
	w, ids := laterOf(t, res)
	if len(ids) != 20 || w.NextCursor == "" || ids[0] != "t000" {
		t.Fatalf("first page: %d tasks, next %q, first %v", len(ids), w.NextCursor, ids[:1])
	}

	for range 2 {
		res, rerr = f.s.agendaTasks(ctx, parseJSON(t, fmt.Sprintf(`{"cursor":%q}`, w.NextCursor)))
		if rerr != nil {
			t.Fatalf("next page: %+v", rerr)
		}
		w, ids = laterOf(t, res)
	}
	if len(ids) != 5 || w.NextCursor != "" || ids[4] != "t044" {
		t.Fatalf("last page: %d tasks, next %q", len(ids), w.NextCursor)
	}
	raw, _ := json.Marshal(res)
	if strings.Contains(string(raw), `"nextCursor":""`) {
		t.Fatalf("an empty nextCursor must be left out: %s", raw)
	}
}

func TestTasksCursorMustBeOneGivenOut(t *testing.T) {
	f := newAgendaFixture(t)
	for _, body := range []string{`{"cursor":"-1"}`, `{"cursor":"abc"}`, `{"cursor":"20"}`, `{"cursor":" "}`, `{"cursor":20}`} {
		_, rerr := f.s.agendaTasks(context.Background(), parseJSON(t, body))
		if rerr == nil || rerr.Code != -32602 {
			t.Errorf("%s: rerr = %+v, want -32602", body, rerr)
		}
	}
}

// Only Later pages: Today stays whole when a page is asked for.
func TestTasksTodayIsNotPaged(t *testing.T) {
	f := newAgendaFixture(t)
	m := agendaMapping()
	f.serve(agendaServer, []mcpclient.Tool{tool("list_tasks")}, readRules, &m)
	ctx := context.Background()
	at := f.now.UTC().Format("2006-01-02T15:04:05Z")
	var items []store.Item
	for i := range 25 {
		items = append(items, store.Item{ServerID: agendaServer, Kind: "task", ItemID: fmt.Sprintf("t%02d", i),
			Data: fmt.Sprintf(`{"ID":"t%02d","Title":"Task","Due":%q}`, i, at)})
	}
	if err := f.st.ReplaceItems(ctx, store.ItemSource{ServerID: agendaServer, Kind: "task", FetchedAt: at, Checked: at, OK: true}, items); err != nil {
		t.Fatal(err)
	}
	res, rerr := f.s.agendaTasks(ctx, parseJSON(t, `{"cursor":""}`))
	if rerr != nil {
		t.Fatalf("%+v", rerr)
	}
	raw, _ := json.Marshal(res)
	var w pageWire
	if err := json.Unmarshal(raw, &w); err != nil {
		t.Fatal(err)
	}
	for _, s := range w.Sections {
		if s.ID == "today" && len(s.Tasks) == 25 && w.NextCursor == "" {
			return
		}
	}
	t.Fatalf("today was paged: %s", raw)
}
