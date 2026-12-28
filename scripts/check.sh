#!/usr/bin/env bash
# One gate for all offline checks. Run from anywhere: scripts/check.sh
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

step() { printf '\n== %s\n' "$1"; }

step "Node version (>= 22.13: node:sqlite in the wire tests)"
node -e '
  const [maj, min] = process.versions.node.split(".").map(Number);
  if (maj < 22 || (maj === 22 && min < 13)) { console.error("Node >= 22.13 required, found " + process.version); process.exit(1); }
  console.log(process.version);
'

step "JSON files parse"
for f in .claude/settings.json gateway/package.json gateway/config.example.json gateway/test/fixtures/*.json; do
  node -e 'JSON.parse(require("fs").readFileSync(process.argv[1], "utf8"))' "$f"
  echo "ok  $f"
done

step "Gateway dependencies installed"
if [ ! -f gateway/node_modules/ws/package.json ]; then
  echo "Missing gateway/node_modules. Run: npm ci --prefix gateway" >&2
  exit 1
fi
echo "ok  ws $(node -p 'require("./gateway/node_modules/ws/package.json").version')"

step "Syntax check"
while IFS= read -r -d '' f; do
  node --check "$f"
done < <(find gateway/test gateway/scripts scripts -type f \( -name '*.js' -o -name '*.mjs' \) -print0)
echo "ok"

step "Go toolchain (>= 1.26)"
if ! command -v go > /dev/null 2>&1; then
  echo "Go is missing. Install Go 1.26 or later (macOS: brew install go)." >&2
  exit 1
fi
go version

step "Go gateway: vet, unit tests, build"
(cd gateway && go vet ./... && go test ./... && go build -trimpath -o bin/acpcode-gateway ./cmd/acpcode-gateway)
echo "ok  gateway/bin/acpcode-gateway"
step "Gateway deterministic simulation tests"
(cd gateway && go test ./internal/server -run '^(TestSim|FuzzSim)' && go test -race ./internal/server -run '^TestSim')
echo "ok"

step "Gateway wire tests against the Go gateway"
ACPCODE_GATEWAY_CMD="[\"$ROOT/gateway/bin/acpcode-gateway\"]" npm test --prefix gateway --silent

step "App release script tests"
node --test scripts/test/testflight.test.mjs

step "Gateway dry run with the example config"
# The example names /Users/you paths and needs the programs file that setup writes. The check gives
# it throwaway folders, a placeholder secrets file and a programs file in a temp folder, and leaves
# the example text otherwise as written.
example_dir="$(mktemp -d "${TMPDIR:-/tmp}/acpcode-check-XXXXXX")"
trap 'rm -rf "$example_dir"' EXIT
mkdir -p "$example_dir/projects/workspace" "$example_dir/state"
printf 'ANTHROPIC_AUTH_TOKEN=check-only\nANTHROPIC_MODEL=check\n' > "$example_dir/claude.env"
chmod 600 "$example_dir/claude.env"
sed -e "s#/Users/you/acpcode/projects#$example_dir/projects#" \
    -e "s#/Users/you/acpcode/claude.env#$example_dir/claude.env#" \
    gateway/config.example.json > "$example_dir/config.json"
cat > "$example_dir/state/programs.json" <<'JSON'
{"version":1,"programs":{"bob":{"path":"/opt/homebrew/bin/bob"},"claude-agent-acp":{"path":"/opt/homebrew/bin/claude-agent-acp"},"omp":{"path":"/opt/homebrew/bin/omp"},"srt":{"path":"/opt/homebrew/bin/srt"}}}
JSON
chmod 600 "$example_dir/state/programs.json"
gateway/bin/acpcode-gateway --config "$example_dir/config.json" --dry-run > /dev/null
echo "ok"

step "No secrets in the overlay"
# grep exits 0 on a match (fail), 1 on no match (pass), 2 on an error (fail, and the error is shown).
set +e
grep -rInE --exclude-dir=node_modules --exclude-dir=.git -e '-----BEGIN [A-Z ]*PRIVATE KEY-----' gateway docs deploy scripts .claude CLAUDE.md FORK.md
scan=$?
set -e
if [ "$scan" -eq 0 ]; then
  echo "Private key material found" >&2
  exit 1
fi
if [ "$scan" -ne 1 ]; then
  echo "Secret scan did not run (grep exit $scan)" >&2
  exit 1
fi
if grep -nE '"(token|secret|password)"[[:space:]]*:' gateway/config.example.json; then
  echo "A raw secret key name is in gateway/config.example.json" >&2
  exit 1
fi
echo "ok"

step "Docs cross-check"
node scripts/check-docs.mjs

step "Swift package tests (macOS only)"
if [ "$(uname -s)" = "Darwin" ] && command -v swift > /dev/null 2>&1; then
  for pkg in ACPCodeTransport ACPClient AppServerClient; do
    if [ -d "$pkg" ]; then
      swift test --package-path "$pkg"
    fi
  done
else
  echo "SKIP: Swift package tests need macOS (ACPClient uses Network.framework)"
fi

printf '\nAll checks passed.\n'
