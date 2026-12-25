package mcpservers

import (
	"errors"
	"slices"
	"testing"
)

func mustSubmit(t *testing.T, text string) Submitted {
	t.Helper()
	sub, err := ParseSubmitted([]byte(text))
	if err != nil {
		t.Fatalf("ParseSubmitted(%s): %v", text, err)
	}
	return sub
}

func TestParseSubmittedRefusesWhatCouldShowOneThingAndStoreAnother(t *testing.T) {
	for name, text := range map[string]string{
		"duplicate key":       `{"name":"a","name":"b","transport":"http"}`,
		"case duplicate key":  `{"name":"a","Name":"b","transport":"http"}`,
		"unknown field":       `{"name":"a","transport":"http","bogus":1}`,
		"trailing data":       `{"name":"a","transport":"http"} {"x":1}`,
		"not an object":       `["a"]`,
		"duplicate in a pair": `{"name":"a","transport":"http","headers":[{"name":"X","name":"Y","value":"v"}]}`,
	} {
		if _, err := ParseSubmitted([]byte(text)); err == nil {
			t.Fatalf("%s: accepted %s", name, text)
		}
	}
}

func TestParseSubmittedKeepsOmittedSecretsAndFindsPairsWithoutValue(t *testing.T) {
	sub := mustSubmit(t, `{"name":"docs","transport":"http","url":"https://m.example.test/mcp","headers":[{"name":"X-Key"}]}`)
	if !sub.Keep["args"] || !sub.Keep["env"] || sub.Keep["headers"] {
		t.Fatalf("keep = %v", sub.Keep)
	}
	if !slices.Equal(sub.NoValue["headers"], []string{"X-Key"}) {
		t.Fatalf("no value = %v", sub.NoValue)
	}
	nullish := mustSubmit(t, `{"name":"docs","transport":"http","url":"https://m.example.test/mcp","headers":null}`)
	if !nullish.Keep["headers"] {
		t.Fatal("a null list is kept, like an absent one")
	}
}

func TestPlanKeepsStoredSecretsWhenWhatRunsIsUnchanged(t *testing.T) {
	lib := Open(t.TempDir())
	if _, err := lib.Put(httpInput("docs")); err != nil {
		t.Fatal(err)
	}
	list, _ := lib.List()
	sub := mustSubmit(t, `{"id":"`+list[0].ID+`","name":"docs","transport":"http","url":"https://mcp.example.test/mcp","headers":[{"name":"X-Api-Key"}]}`)
	txn, unlock, err := lib.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	in, ch, err := txn.Plan(sub)
	if err != nil {
		t.Fatal(err)
	}
	if ch.Forget || ch.Rekey || len(in.Headers) != 1 || in.Headers[0].Value != secretHeader {
		t.Fatalf("plan = %+v %+v", in, ch)
	}
}

func TestPlanRefusesAChangedURLWithoutTheSecrets(t *testing.T) {
	lib := Open(t.TempDir())
	if _, err := lib.Put(httpInput("docs")); err != nil {
		t.Fatal(err)
	}
	list, _ := lib.List()
	txn, unlock, err := lib.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	moved := mustSubmit(t, `{"id":"`+list[0].ID+`","name":"docs","transport":"http","url":"https://elsewhere.example.test/mcp"}`)
	if _, _, err := txn.Plan(moved); !errors.Is(err, ErrSecretsNeeded) {
		t.Fatalf("a moved URL kept a stored secret: %v", err)
	}
	again := mustSubmit(t, `{"id":"`+list[0].ID+`","name":"docs","transport":"http","url":"https://elsewhere.example.test/mcp","headers":[{"name":"X-Api-Key","value":"new"}]}`)
	in, ch, err := txn.Plan(again)
	if err != nil || !ch.Forget || !ch.Rekey || in.Headers[0].Value != "new" {
		t.Fatalf("plan with the secret sent again = %+v %+v %v", in, ch, err)
	}
}

func TestPlanRekeysAStdioServerWhenItsDomainsChange(t *testing.T) {
	lib := Open(t.TempDir())
	entry := stdioInput("local")
	entry.AllowedDomains = []string{"a.example.test"}
	if _, err := lib.Put(entry); err != nil {
		t.Fatal(err)
	}
	list, _ := lib.List()
	txn, unlock, err := lib.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	widened := mustSubmit(t, `{"id":"`+list[0].ID+`","name":"local","transport":"stdio","command":"/opt/acp/SECRET-CMD-4410","allowedDomains":["b.example.test"],"env":[{"name":"API_KEY"}]}`)
	if _, _, err := txn.Plan(widened); !errors.Is(err, ErrSecretsNeeded) {
		t.Fatalf("widened domains kept the env secret: %v", err)
	}
}

func TestPlanNeedsAValueForANewPairAndForgetsOnACommandChange(t *testing.T) {
	lib := Open(t.TempDir())
	if _, err := lib.Put(stdioInput("local")); err != nil {
		t.Fatal(err)
	}
	list, _ := lib.List()
	txn, unlock, err := lib.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	fresh := mustSubmit(t, `{"name":"new","transport":"stdio","command":"/bin/x","env":[{"name":"NOPE"}]}`)
	if _, _, err := txn.Plan(fresh); !errors.Is(err, ErrSecretMissing) {
		t.Fatalf("a new pair without a value: %v", err)
	}
	changed := mustSubmit(t, `{"id":"`+list[0].ID+`","name":"local","transport":"stdio","command":"/bin/other","args":[],"env":[]}`)
	_, ch, err := txn.Plan(changed)
	if err != nil || !ch.Forget {
		t.Fatalf("a changed command must forget the rules: %+v %v", ch, err)
	}
}
