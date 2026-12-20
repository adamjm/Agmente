package store

import (
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"
)

func TestOpenInsideSynctestBubble(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "gateway.db")
		s, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
		}()
		if _, err := s.AppendEvent(t.Context(), "sim-session", "update", []byte(`{"jsonrpc":"2.0"}`)); err != nil {
			t.Fatal(err)
		}
	})
}

func TestConcurrentStoreInsideSynctestBubble(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, err := Open(filepath.Join(t.TempDir(), "gateway.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
		}()
		ctx := t.Context()
		results := make(chan error, 2)
		for range 2 {
			go func() {
				_, err := s.AppendEvent(ctx, "sim-session", "update", []byte(`{"jsonrpc":"2.0"}`))
				results <- err
			}()
		}
		time.Sleep(time.Second)
		for range 2 {
			if err := <-results; err != nil {
				t.Fatal(err)
			}
		}
		head, err := s.HeadSeq(ctx, "sim-session")
		if err != nil {
			t.Fatal(err)
		}
		if head != 2 {
			t.Fatalf("head seq = %d; want 2", head)
		}
	})
}
