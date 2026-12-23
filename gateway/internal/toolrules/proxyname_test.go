package toolrules

import (
	"regexp"
	"strings"
	"testing"
)

var validProxyName = regexp.MustCompile(`^mcp__gw_[A-Za-z0-9_-]+$`)

func TestProxyNameCleanIsUnaltered(t *testing.T) {
	if got := ProxyName("mail", "list_messages"); got != "mcp__gw_mail_list_messages" {
		t.Fatalf("clean name = %q", got)
	}
}

func TestProxyNameLimitsAndCharset(t *testing.T) {
	long := strings.Repeat("a", 200)
	inputs := [][2]string{
		{long, long},
		{"mail", "send message with spaces"},
		{"mail", "tool/name.with:dots"},
		{"héllo", "wörld"},
		{"", ""},
		{"", "tool"},
		{"server", ""},
	}
	for _, in := range inputs {
		got := ProxyName(in[0], in[1])
		if len(got) > 64 {
			t.Errorf("ProxyName(%q,%q) = %q, %d bytes > 64", in[0], in[1], got, len(got))
		}
		if !validProxyName.MatchString(got) {
			t.Errorf("ProxyName(%q,%q) = %q, bad characters or prefix", in[0], in[1], got)
		}
	}
}

func TestProxyNameIsStable(t *testing.T) {
	a := ProxyName("mail", "send message with spaces")
	b := ProxyName("mail", "send message with spaces")
	if a != b {
		t.Fatalf("not stable: %q vs %q", a, b)
	}
}

func TestProxyNameAlteredGetsHashSuffix(t *testing.T) {
	got := ProxyName("mail", "send message")
	if !regexp.MustCompile(`_[0-9a-f]{16}$`).MatchString(got) {
		t.Fatalf("altered name %q has no hash suffix", got)
	}
}

func TestProxyNameCollisionFree(t *testing.T) {
	// Pairs that would collide if the server and tool were just joined.
	pairs := [][2]string{
		{"a_b", "c"},
		{"a", "b_c"},
		{"mail", "list messages"},
		{"mail", "list_messages"},
		{"mail", "list.messages"},
		{"mail", "list-messages"},
		{"", "tool"},
		{"_", "tool"},
		{"x", "y_0123456789abcdef"},
		{"x_0123456789abcdef", "y"},
	}
	seen := map[string][2]string{}
	for _, p := range pairs {
		got := ProxyName(p[0], p[1])
		if prev, ok := seen[got]; ok {
			t.Fatalf("collision: %q and %q both give %q", prev, p, got)
		}
		seen[got] = p
	}
}

func TestProxyNameLongInputsDifferOnlyInTail(t *testing.T) {
	base := strings.Repeat("a", 100)
	x := ProxyName("s", base+"x")
	y := ProxyName("s", base+"y")
	if x == y {
		t.Fatalf("long inputs with different tails collide: %q", x)
	}
}

// ompName is omp's createMCPToolName for the proxy server "gw", without the
// hashing of names over 64 bytes (mcp/tool-names.ts, omp 18.2.3 and 19.8.11).
func ompName(listed string) string {
	s := regexp.MustCompile(`[^a-z0-9_]+`).ReplaceAllString(strings.ToLower(listed), "_")
	s = strings.Trim(regexp.MustCompile(`_+`).ReplaceAllString(s, "_"), "_")
	if s == "" {
		s = "tool"
	}
	return "mcp__gw_" + strings.TrimPrefix(s, "gw_")
}

func TestListedNameSurvivesOmp(t *testing.T) {
	long := strings.Repeat("a", 200)
	inputs := [][2]string{
		{"mail", "list_messages"}, {"mail", "list-messages"}, {"mail", "list.messages"},
		{"mail", "listMessages"}, {"Mail", "listmessages"}, {"mail", "listmessages"},
		{"my-mail", "x"}, {"my_mail", "x"}, {"mail", "_x_"}, {"mail", "a__b"}, {"mail", "x_"},
		{"gw", "read"}, {"GW", "read"}, {"gw_gw", "read"}, {"-gw-", "gw"}, {"gw", ""},
		{long, long}, {"héllo", "wörld"}, {"\u212a", "x"}, {"", ""},
		{"s", strings.Repeat("a", 54)}, {"s", strings.Repeat("a", 55)},
		{strings.Repeat("a", 38), "_" + long},
	}
	seen := map[string][2]string{}
	for _, in := range inputs {
		listed, full := ListedName(in[0], in[1]), ProxyName(in[0], in[1])
		if full != "mcp__gw_"+listed {
			t.Errorf("%q: full %q is not the prefixed listed name %q", in, full, listed)
		}
		if len(full) > 64 {
			t.Errorf("%q: %q is over 64 bytes", in, full)
		}
		got := ompName(listed)
		if got != full {
			t.Errorf("%q: omp names it %q, we name it %q", in, got, full)
		}
		if prev, ok := seen[got]; ok {
			t.Errorf("collision in omp: %q and %q both give %q", prev, in, got)
		}
		seen[got] = in
	}
}

func TestListedNameLengthBoundary(t *testing.T) {
	fits := strings.Repeat("a", 54) // "s_" + 54 = 56 bytes
	if got := ListedName("s", fits); got != "s_"+fits {
		t.Errorf("56-byte name altered: %q", got)
	}
	if got := ListedName("s", fits+"a"); !hashTail.MatchString(got) || len(got) > 56 {
		t.Errorf("57-byte name = %q", got)
	}
}

// A tool named to look like an altered name must not take that name.
func TestListedNameCannotImitateAHashedName(t *testing.T) {
	altered := ListedName("mail", "send message")
	if got := ListedName("mail", strings.TrimPrefix(altered, "mail_")); got == altered {
		t.Fatalf("an imitating tool took %q", altered)
	}
}
