package config

import (
	"strings"
	"testing"
)

// Per-runner kind (D-167): a runners.<id>.runner block is checked like the shared runner block.

const hostShared = `"runner": {"kind": "host", "allowHost": true},`

// kindRunners is a two-runner config: "bob" with no block of its own, "box" with the given block.
func kindRunners(box string) string {
	return kindRunnersWith(hostShared, `"image": "acpcode-bob:2.0.9", `, box)
}

// kindRunnersWith is kindRunners with the shared block and the box entry's image part given.
func kindRunnersWith(shared, boxImage, box string) string {
	return shared + `"runners": {
	  "bob": {"command": ["bob", "acp"], "envPassthrough": ["PATH"], "image": "acpcode-bob:2.0.9"},
	  "box": {"command": ["bob", "acp"], "envPassthrough": ["PATH"], ` + boxImage + `"runner": ` + box + `}
	}, "defaultRunner": "bob"`
}

func TestRunnerWithoutBlockUsesTheSharedBlock(t *testing.T) {
	cfg, err := runnersConfig(t, `"runner": {"kind": "host", "allowHost": true},
	  "runners": {"bob": {"command": ["bob", "acp"], "envPassthrough": ["PATH"]}}, "defaultRunner": "bob"`, "")
	if err != nil {
		t.Fatalf("valid config refused: %v", err)
	}
	bob, _ := cfg.Agent("bob")
	if bob.Runner.Kind != "host" || cfg.RunnerOf("bob").Kind != "host" {
		t.Fatalf("bob runner = %+v", bob.Runner)
	}
}

func TestRunnerOwnPodmanBlockIsRead(t *testing.T) {
	cfg, err := runnersConfig(t, kindRunners(`{"kind": "podman", "podman": "/opt/podman/bin/podman", "containerUid": 2001}`), "")
	if err != nil {
		t.Fatalf("own podman block refused: %v", err)
	}
	box, _ := cfg.Agent("box")
	if box.Runner.Kind != "podman" || box.Runner.Podman != "/opt/podman/bin/podman" || box.Runner.ContainerUID != 2001 {
		t.Fatalf("box runner = %+v", box.Runner)
	}
	if bob, _ := cfg.Agent("bob"); bob.Runner.Kind != "host" {
		t.Fatalf("bob must keep the shared host block, got %q", bob.Runner.Kind)
	}
}

func TestRunnerOwnBlockOfTheSameKindInheritsTheSharedKeys(t *testing.T) {
	cfg, err := runnersConfig(t, `"runner": {"kind": "apple", "container": "/opt/bin/container", "dns": "192.168.1.1"},
	  "runners": {
	    "bob": {"command": ["bob", "acp"], "envPassthrough": ["PATH"], "image": "localhost/a:1"},
	    "box": {"command": ["bob", "acp"], "envPassthrough": ["PATH"], "image": "localhost/b:1", "runner": {"containerUid": 3000}}
	  }, "defaultRunner": "bob"`, "")
	if err != nil {
		t.Fatalf("config refused: %v", err)
	}
	box, _ := cfg.Agent("box")
	if box.Runner.Container != "/opt/bin/container" || box.Runner.DNS != "192.168.1.1" || box.Runner.ContainerUID != 3000 {
		t.Fatalf("box must inherit the shared apple keys and keep its own uid: %+v", box.Runner)
	}
}

func TestRunnerOwnBlockOfAnotherKindDoesNotInheritTheSharedKeys(t *testing.T) {
	cfg, err := runnersConfig(t, `"runner": {"kind": "apple", "container": "/opt/bin/container", "dns": "192.168.1.1"},
	  "runners": {
	    "bob": {"command": ["bob", "acp"], "envPassthrough": ["PATH"], "image": "localhost/a:1"},
	    "box": {"command": ["bob", "acp"], "envPassthrough": ["PATH"], "image": "localhost/b:1", "runner": {"kind": "podman"}}
	  }, "defaultRunner": "bob"`, "")
	if err != nil {
		t.Fatalf("config refused: %v", err)
	}
	box, _ := cfg.Agent("box")
	if box.Runner.Kind != "podman" || box.Runner.Podman != "podman" || box.Runner.Container != "" || box.Runner.DNS != "" {
		t.Fatalf("box must not take apple keys: %+v", box.Runner)
	}
}

func TestRunnerOwnBlockRefusals(t *testing.T) {
	cases := []struct {
		name, shared, boxImage, box, want string
	}{
		{"podman without an image", hostShared, ``, `{"kind": "podman"}`, "runners.box.image must name the project image"},
		{"unknown key", hostShared, `"image": "acpcode-bob:2.0.9", `, `{"kind": "podman", "srt": "/opt/srt"}`, "runners.box.runner.srt is not a known key for runner.kind \"podman\""},
		{"allowHost in the block", hostShared, `"image": "acpcode-bob:2.0.9", `, `{"kind": "host", "allowHost": true}`, "runners.box.runner.allowHost is set once, in the shared runner block"},
		{"host without shared allowHost", `"runner": {"kind": "podman", "podman": "/opt/podman/bin/podman"},`, ``, `{"kind": "host"}`, "runners.box.runner.kind \"host\" runs agents without a container"},
		{"srt without domains", hostShared, `"image": "acpcode-bob:2.0.9", `, `{"kind": "srt", "srt": "/opt/homebrew/bin/srt"}`, "runners.box.runner.allowedDomains must list"},
		{"srt path inside a root", hostShared, `"image": "acpcode-bob:2.0.9", `, `{"kind": "srt", "srt": "/tmp/acp-test-root/srt", "allowedDomains": ["example.com"]}`, "runners.box.runner.srt must lie outside the project roots"},
		{"bad container path", hostShared, `"image": "acpcode-bob:2.0.9", `, `{"kind": "apple", "container": "container"}`, "runners.box.runner.container must be an absolute path"},
		{"bad dns", hostShared, `"image": "acpcode-bob:2.0.9", `, `{"kind": "apple", "dns": "not-an-ip"}`, "runners.box.runner.dns must be an IP address"},
		{"bad uid", hostShared, `"image": "acpcode-bob:2.0.9", `, `{"kind": "podman", "containerUid": 0}`, "runners.box.runner.containerUid must be an integer from 1 to 65535"},
		{"unknown kind", hostShared, `"image": "acpcode-bob:2.0.9", `, `{"kind": "docker"}`, "runners.box.runner.kind must be"},
		{"not an object", hostShared, `"image": "acpcode-bob:2.0.9", `, `"srt"`, "runners.box.runner must be an object"},
		{"bad allowedDomains", hostShared, `"image": "acpcode-bob:2.0.9", `, `{"kind": "srt", "srt": "/opt/homebrew/bin/srt", "allowedDomains": ["*"]}`, "runners.box.runner.allowedDomains[0] must be a lowercase host name"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := runnersConfig(t, kindRunnersWith(c.shared, c.boxImage, c.box), "")
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want a refusal containing %q, got %v", c.want, err)
			}
		})
	}
}

func TestRunnerOwnBlockSetsItsDomainsOnce(t *testing.T) {
	members := hostShared + `"runners": {
	  "box": {"command": ["bob", "acp"], "envPassthrough": ["PATH"], "allowedDomains": ["a.example.com"],
	          "runner": {"kind": "srt", "srt": "/opt/homebrew/bin/srt", "allowedDomains": ["b.example.com"]}}
	}, "defaultRunner": "box"`
	_, err := runnersConfig(t, members, "")
	if err == nil || !strings.Contains(err.Error(), "set it in one place") {
		t.Fatalf("both places refused: want \"set it in one place\", got %v", err)
	}
}

func TestRunnerOwnSRTBlockUsesItsOwnDomains(t *testing.T) {
	cfg, err := runnersConfig(t, kindRunners(`{"kind": "srt", "srt": "/opt/homebrew/bin/srt", "allowedDomains": ["b.example.com"], "allowLocalBinding": true}`), "")
	if err != nil {
		t.Fatalf("own srt block refused: %v", err)
	}
	box, _ := cfg.Agent("box")
	if box.Runner.Kind != "srt" || !box.Runner.AllowLocalBinding || strings.Join(box.AllowedDomains, ",") != "b.example.com" {
		t.Fatalf("box = %+v domains %v", box.Runner, box.AllowedDomains)
	}
}

func TestSandboxRunnerPicksAnSRTBlock(t *testing.T) {
	cfg, err := runnersConfig(t, kindRunners(`{"kind": "srt", "srt": "/opt/homebrew/bin/srt", "allowedDomains": ["b.example.com"]}`), "")
	if err != nil {
		t.Fatalf("config refused: %v", err)
	}
	if got := cfg.SandboxRunner(); got.Kind != "srt" || got.SRT != "/opt/homebrew/bin/srt" {
		t.Fatalf("sandbox runner = %+v, want the srt block", got)
	}
}
