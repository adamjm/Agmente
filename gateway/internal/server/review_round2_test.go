package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// retireOnce takes the routine lock, so it cannot write a routine while a save holds it.
func TestRetireOnceWaitsForASave(t *testing.T) {
	f := newSchedFixture(t)
	f.addKindRoutine(t, routineA, onceJSON(t, "2026-12-23", "07:00"))
	ctx := context.Background()
	r, err := f.db.GetRoutine(ctx, routineA)
	if err != nil || r == nil {
		t.Fatal(err)
	}
	unlock, rerr := f.s.lockRoutines()
	if rerr != nil {
		t.Fatal(rerr)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.sc.retireOnce(ctx, *r)
	}()
	time.Sleep(150 * time.Millisecond)
	cur, _ := f.db.GetRoutine(ctx, routineA)
	unlock()
	<-done
	if !cur.Enabled {
		t.Fatal("the routine was written while a save held the lock")
	}
}

// An agent swaps its folder for a link while it is read. Nothing outside the Agents folder may come
// back, whichever moment the swap lands.
func TestAgentFolderSwappedForALinkGivesNothingFromOutside(t *testing.T) {
	base := t.TempDir()
	agents, outside := filepath.Join(base, "agents"), filepath.Join(base, "outside")
	const marker = "OUTSIDE-TEXT"
	for dir, text := range map[string]string{filepath.Join(agents, "mail"): "inside", outside: marker} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "agent.md"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	stop, stopped := make(chan struct{}), make(chan struct{})
	mail, kept := filepath.Join(agents, "mail"), filepath.Join(base, "kept")
	go func() {
		defer close(stopped)
		for {
			select {
			case <-stop:
				return
			default:
			}
			_ = os.Rename(mail, kept)
			_ = os.Symlink("../outside", mail)
			_ = os.Remove(mail)
			_ = os.Rename(kept, mail)
		}
	}()
	defer func() { close(stop); <-stopped }()
	root, err := os.OpenRoot(agents)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	s := &Server{}
	for i, start := 0, time.Now(); time.Since(start) < 4*time.Second; i++ {
		p, rerr := s.readAgentFolder(root, "mail")
		if rerr != nil {
			continue
		}
		for _, file := range p.Folder.Files {
			if strings.Contains(string(file.Data), marker) {
				t.Fatalf("read %d returned a file from outside the Agents folder", i)
			}
		}
	}
}
