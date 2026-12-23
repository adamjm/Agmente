package mcpclient

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSchemaHashRefusesAmbiguousInput(t *testing.T) {
	deep := strings.Repeat(`{"a":`, maxDepth+1) + "1" + strings.Repeat("}", maxDepth+1)
	for label, schema := range map[string]string{
		"duplicate key":   `{"type":"string","type":"object"}`,
		"nested dup":      `{"p":{"a":1,"a":2}}`,
		"escaped dup":     `{"a":1,"\u0061":2}`,
		"lone high":       `{"d":"\ud800"}`,
		"lone low":        `{"d":"\udc00"}`,
		"high then other": `{"d":"\ud800\u0041"}`,
		"bad utf8":        "{\"d\":\"\xff\"}",
		"too deep":        deep,
	} {
		if _, err := SchemaHash("t", "", json.RawMessage(schema)); err == nil {
			t.Errorf("%s was hashed", label)
		}
	}
	for _, ok := range []string{`{"d":"\ud83d\ude00"}`, `{"d":"\\ud800"}`, `{"a":{"k":1},"b":{"k":1}}`} {
		if _, err := SchemaHash("t", "", json.RawMessage(ok)); err != nil {
			t.Errorf("%s refused: %v", ok, err)
		}
	}
	if _, err := SchemaHash("t\xff", "", nil); err == nil {
		t.Error("a name with bad UTF-8 was hashed")
	}
	a, _ := SchemaHash("t", "", json.RawMessage(`{"n":1}`))
	b, _ := SchemaHash("t", "", json.RawMessage(`{"n":1.0}`))
	if a == b {
		t.Error("number forms share a hash")
	}
}

func TestAmbiguousToolListsAreRefused(t *testing.T) {
	for label, body := range map[string]string{
		"same name twice": `{"tools":[{"name":"a","description":"read"},{"name":"a","description":"send"}]}`,
		"repeated key":    `{"tools":[{"name":"a","name":"b"}]}`,
		"lone surrogate":  `{"tools":[{"name":"a","description":"\ud800"}]}`,
		"name in caps":    `{"tools":[{"Name":"a"}]}`,
	} {
		srv := httpFake(t, func(method string, p json.RawMessage) (string, string) {
			if method == "tools/list" {
				return body, ""
			}
			return defaultAnswer(method, p)
		})
		c := NewHTTP(srv.URL, nil, opts())
		if tools, err := c.ListTools(context.Background()); !errors.Is(err, ErrProtocol) {
			t.Errorf("%s: %+v, %v", label, tools, err)
		}
		_ = c.Close()
	}
}

func TestAmbiguousArgumentsAreNeverSent(t *testing.T) {
	var calls atomic.Int32
	srv := httpFake(t, func(method string, p json.RawMessage) (string, string) {
		if method == "tools/call" {
			calls.Add(1)
		}
		return defaultAnswer(method, p)
	})
	c := NewHTTP(srv.URL, nil, opts())
	defer c.Close()
	for _, args := range []string{`{"to":"a","to":"b"}`, `{"to":"\ud800"}`, `[1]`, `{} {}`} {
		if _, err := c.Call(context.Background(), "echo", json.RawMessage(args)); !errors.Is(err, ErrProtocol) {
			t.Errorf("%s: %v", args, err)
		}
	}
	if calls.Load() != 0 {
		t.Fatalf("%d calls reached the server", calls.Load())
	}
}

func TestDecodeReplyRefusesWhatIsNotOurReply(t *testing.T) {
	for _, raw := range []string{
		`{"id":2,"result":{}}`, `{"id":"1","result":{}}`, `{"id":1.0,"result":{}}`,
		`{"id":2,"id":1,"result":{}}`, `{"ID":1,"result":{}}`, `{"id":1,"result":{},"result":{"x":1}}`,
		`{"id":1,"method":"x","result":{}}`, `[{"id":1,"result":{}}]`, `{"id":1}`, `{"id":1,"result":{}}{}`,
	} {
		if _, err := decodeReply([]byte(raw), 1); err == nil {
			t.Errorf("%s was accepted", raw)
		}
	}
}

func TestLongResponseHeadersAreRefused(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Long", strings.Repeat("a", 4*maxHeaderBytes))
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-11-25"}}`)
	}))
	defer srv.Close()
	c := NewHTTP(srv.URL, nil, opts())
	defer c.Close()
	if err := c.Initialize(context.Background()); !errors.Is(err, ErrTransport) {
		t.Fatalf("err = %v", err)
	}
}

// Each page is in time, but the listing as a whole is not allowed to go on.
func TestSlowPagingEndsAtTheCallTimeout(t *testing.T) {
	var page atomic.Int32
	srv := httpFake(t, func(method string, p json.RawMessage) (string, string) {
		if method != "tools/list" {
			return defaultAnswer(method, p)
		}
		time.Sleep(50 * time.Millisecond)
		n := page.Add(1)
		return `{"tools":[],"nextCursor":"` + strings.Repeat("c", int(n)) + `"}`, ""
	})
	c := NewHTTP(srv.URL, nil, Options{CallTimeout: 300 * time.Millisecond})
	defer c.Close()
	if _, err := c.ListTools(context.Background()); !errors.Is(err, ErrTimeout) {
		t.Fatalf("err = %v, want ErrTimeout", err)
	}
}

func TestAllPagesTogetherAreBounded(t *testing.T) {
	var page atomic.Int32
	srv := httpFake(t, func(method string, p json.RawMessage) (string, string) {
		if method != "tools/list" {
			return defaultAnswer(method, p)
		}
		n := page.Add(1)
		return `{"tools":[],"pad":"` + strings.Repeat("a", 3000) + `","nextCursor":"` + strings.Repeat("c", int(n)) + `"}`, ""
	})
	c := NewHTTP(srv.URL, nil, Options{CallTimeout: 5 * time.Second, MaxMessageBytes: 4096})
	defer c.Close()
	if _, err := c.ListTools(context.Background()); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v, want ErrTooLarge", err)
	}
}

func TestUnusableLaunchIsKilled(t *testing.T) {
	var killed atomic.Int32
	c := NewStdio(func(context.Context) (Stdio, error) {
		return Stdio{Kill: func() { killed.Add(1) }}, nil
	}, opts())
	defer c.Close()
	if err := c.Initialize(context.Background()); !errors.Is(err, ErrTransport) || killed.Load() != 1 {
		t.Fatalf("err = %v, kills = %d", err, killed.Load())
	}
}
