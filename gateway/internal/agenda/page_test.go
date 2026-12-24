package agenda

import (
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"acpcode/gateway/internal/mapping"
)

// later builds n tasks and returns them in section order: some with a due time, some without, with
// repeated titles so that server and id decide ties.
func later(n int) []Task {
	due := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	out := make([]Task, n)
	for i := range out {
		t := Task{ServerID: fmt.Sprintf("s%d", i%2), Task: mapping.Task{ID: fmt.Sprintf("t%03d", i), Title: fmt.Sprintf("title %d", i%3)}}
		if i%4 == 0 {
			d := due.Add(time.Duration(i%8) * time.Hour)
			t.Due = &d
		}
		out[i] = t
	}
	sortTasks(out)
	return out
}

func ids(tasks []Task) []string {
	out := []string{}
	for _, t := range tasks {
		out = append(out, t.ServerID+"/"+t.ID)
	}
	return out
}

func page(t *testing.T, tasks []Task, cursor string) ([]Task, string) {
	t.Helper()
	p, next, err := PageTasks(tasks, cursor)
	if err != nil {
		t.Fatal(err)
	}
	return p, next
}

func TestPageTasksCoversEveryTaskOnce(t *testing.T) {
	all := later(65)
	var got []string
	cursor, pages := "", 0
	for {
		p, next := page(t, all, cursor)
		got = append(got, ids(p)...)
		pages++
		if next == "" {
			break
		}
		if len(p) != LaterPageSize || pages > 10 {
			t.Fatalf("page %d: %d tasks", pages, len(p))
		}
		cursor = next
	}
	if pages != 4 || !slices.Equal(got, ids(all)) {
		t.Fatalf("%d pages, got %v", pages, got)
	}
}

// Tasks leaving or arriving between two pages must not skip or repeat the ones that stayed.
func TestPageTasksIsStableWhenTheListChanges(t *testing.T) {
	all := later(45)
	_, next := page(t, all, "")
	want := ids(all[LaterPageSize : 2*LaterPageSize])

	// Three tasks of the first page go, the last one of it (the cursor's own task) among them.
	removed := slices.Concat(all[3:17], all[20:])
	if p, _ := page(t, removed, next); !slices.Equal(ids(p), want) {
		t.Fatalf("after removals: %v, want %v", ids(p), want)
	}
	// A task that sorts before the cursor arrives.
	early := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	added := append([]Task{{ServerID: "s0", Task: mapping.Task{ID: "new", Title: "new", Due: &early}}}, all...)
	if p, _ := page(t, added, next); !slices.Equal(ids(p), want) {
		t.Fatalf("after an insert: %v, want %v", ids(p), want)
	}
}

func TestSectionOrderDoesNotDependOnInputOrder(t *testing.T) {
	all := later(30)
	reversed := slices.Clone(all)
	slices.Reverse(reversed)
	sortTasks(reversed)
	if !slices.Equal(ids(reversed), ids(all)) {
		t.Fatalf("order depends on the input: %v", ids(reversed))
	}
}

func TestPageTasksExactMultipleHasNoEmptyNextPage(t *testing.T) {
	all := later(40)
	_, next := page(t, all, "")
	p, next := page(t, all, next)
	if len(p) != 20 || next != "" {
		t.Fatalf("len %d next %q; want 20 and no more", len(p), next)
	}
}

func TestPageTasksEmptyListIsNotNil(t *testing.T) {
	p, next := page(t, nil, "")
	if p == nil || len(p) != 0 || next != "" {
		t.Fatalf("page = %#v next %q; want an empty non-nil slice", p, next)
	}
}

func TestPageTasksRefusesAForeignCursor(t *testing.T) {
	enc := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	for _, c := range []string{"-1", "20", "abc", " ", enc(`{}`), enc(`{"s":"a","i":"b","x":1}`), enc(`[1]`)} {
		if _, _, err := PageTasks(later(3), c); !errors.Is(err, ErrCursor) {
			t.Errorf("%q: err = %v, want ErrCursor", c, err)
		}
	}
}

// Two servers may use one id, and a page may end on a dated task: both must page without loss.
func TestPageTasksWithDatedTasksAndSharedIDs(t *testing.T) {
	due := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	var all []Task
	for i := range 25 {
		for _, server := range []string{"b", "a"} {
			d := due.AddDate(0, 0, i/5)
			all = append(all, Task{ServerID: server, Task: mapping.Task{ID: fmt.Sprintf("t%02d", i), Title: "same", Due: &d}})
		}
	}
	sortTasks(all)
	if got := ids(all[:2]); !slices.Equal(got, []string{"a/t00", "a/t01"}) {
		t.Fatalf("ties are not ordered by server then id: %v", got)
	}
	var got []string
	for cursor, n := "", 0; n < 5; n++ {
		p, next := page(t, all, cursor)
		got = append(got, ids(p)...)
		if cursor = next; next == "" {
			break
		}
	}
	if !slices.Equal(got, ids(all)) {
		t.Fatalf("pages = %v", got)
	}
}
