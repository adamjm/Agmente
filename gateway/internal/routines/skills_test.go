package routines

import (
	"strings"
	"testing"
)

func TestDigestUnchangedWithoutExtras(t *testing.T) {
	if DigestSkills([]byte("a"), []byte("b"), nil) != Digest([]byte("a"), []byte("b")) {
		t.Fatal("no extra skill must keep the old digest")
	}
}

func TestDigestCoversExtrasAndOrder(t *testing.T) {
	a, b := []byte("a"), []byte("b")
	one := DigestSkills(a, b, []NamedSkill{{"x", []byte("1")}})
	if one == Digest(a, b) {
		t.Fatal("an extra skill must change the digest")
	}
	two := DigestSkills(a, b, []NamedSkill{{"y", []byte("2")}, {"x", []byte("1")}})
	if two != DigestSkills(a, b, []NamedSkill{{"x", []byte("1")}, {"y", []byte("2")}}) {
		t.Fatal("the order of extras must not matter")
	}
	if DigestSkills(a, b, []NamedSkill{{"x", []byte("2")}}) == one {
		t.Fatal("changed skill text must change the digest")
	}
}

func TestValidExtraSkills(t *testing.T) {
	bad := [][]NamedSkill{
		{{"Bad Name", []byte("x")}},
		{{"../x", []byte("x")}},
		{{"x", []byte("1")}, {"x", []byte("2")}},
		{{"x", make([]byte, MaxFileBytes+1)}},
	}
	for i, c := range bad {
		if ValidExtraSkills(c) == nil {
			t.Fatalf("case %d must be refused", i)
		}
	}
	if err := ValidExtraSkills([]NamedSkill{{"ok-name", []byte("x")}}); err != nil {
		t.Fatal(err)
	}
}

func TestStoreRoundTripWithSkillsAndOldVersion(t *testing.T) {
	st, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	id := "0123456789ab"
	extras := []NamedSkill{{"two", []byte("second")}, {"one", []byte("first")}}
	digest, err := st.WriteVersionSkills(id, 1, []byte("agent"), []byte("skill"), extras)
	if err != nil {
		t.Fatal(err)
	}
	a, s, got, err := st.ReadVersionSkills(id, 1, digest)
	if err != nil {
		t.Fatal(err)
	}
	if string(a) != "agent" || string(s) != "skill" || len(got) != 2 || got[0].Name != "one" || string(got[1].Content) != "second" {
		t.Fatalf("read back: %q %q %+v", a, s, got)
	}
	// An old version (no skills folder) still verifies with its own digest.
	old, err := st.WriteVersion(id, 2, []byte("a2"), []byte("s2"))
	if err != nil {
		t.Fatal(err)
	}
	_, _, none, err := st.ReadVersionSkills(id, 2, old)
	if err != nil || none != nil {
		t.Fatalf("old version: %v %+v", err, none)
	}
	if _, _, _, err := st.ReadVersionSkills(id, 1, old); err == nil {
		t.Fatal("a wrong digest must be refused")
	}
}

func TestFirstPromptSkillsAddsEachSkill(t *testing.T) {
	text := FirstPromptSkills([]byte("A"), []byte("S"), []NamedSkill{{"x", []byte("X body")}})
	if !strings.Contains(text, `<skill name="x">`) || !strings.Contains(text, "X body") {
		t.Fatalf("missing skill: %s", text)
	}
	if FirstPromptSkills([]byte("A"), []byte("S"), nil) != FirstPrompt([]byte("A"), []byte("S")) {
		t.Fatal("no extras must give the old prompt")
	}
}
