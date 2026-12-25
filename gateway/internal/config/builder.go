package config

// The builder block (D-165): where the Agents project lives, and the programs that run an agent's
// tool servers. Absent means the defaults: the Agents project is made under the first root, and the
// programs come from the fixed folders the gateway searches (never from a project or the PATH).

import (
	"path/filepath"
	"strings"

	"acpcode/gateway/internal/jsonv"
)

// Builder is the validated builder block.
type Builder struct {
	Path   string // absolute folder of the Agents project; "" for the default under the first root
	Node   string // absolute node program for tool servers; "" to search the fixed folders
	Python string // absolute python3 program; "" to search the fixed folders
}

var builderKeys = map[string]bool{"path": true, "node": true, "python": true}

// validateBuilder returns the builder setting (nil when absent) and any errors. roots are the project
// roots; workspace is the productivity workspace folder ("" when there is none).
func validateBuilder(v *jsonv.Value, roots []string, workspace string) (*Builder, []string) {
	if v.IsNull() {
		return nil, nil
	}
	if v.Kind != jsonv.Object {
		return nil, []string{"builder must be an object"}
	}
	var errs []string
	for _, k := range v.Keys {
		if !builderKeys[k] {
			errs = append(errs, "builder."+k+" is not a known key")
		}
	}
	b := &Builder{}
	if p := v.Get("path"); !p.IsNull() {
		s, ok := p.StringValue()
		switch {
		case !ok || !filepath.IsAbs(s) || filepath.Clean(s) != s:
			errs = append(errs, "builder.path must be a clean absolute folder path")
		case !insideAnyRoot(s, roots):
			errs = append(errs, "builder.path must be inside a project root")
		case workspace != "" && (s == workspace || strings.HasPrefix(s, workspace+string(filepath.Separator))):
			errs = append(errs, "builder.path must be outside the productivity workspace")
		default:
			b.Path = s
		}
	}
	for _, f := range []struct {
		key string
		dst *string
	}{{"node", &b.Node}, {"python", &b.Python}} {
		if p := v.Get(f.key); !p.IsNull() {
			s, ok := p.StringValue()
			if !ok || !filepath.IsAbs(s) || filepath.Clean(s) != s || strings.ContainsAny(s, "=\x00") {
				errs = append(errs, "builder."+f.key+" must be a clean absolute path to the program")
				continue
			}
			if insideAnyRoot(s, roots) {
				errs = append(errs, "builder."+f.key+" must not be inside a project root")
				continue
			}
			*f.dst = s
		}
	}
	return b, errs
}

func insideAnyRoot(p string, roots []string) bool {
	for _, r := range roots {
		if p == r || strings.HasPrefix(p, strings.TrimSuffix(r, string(filepath.Separator))+string(filepath.Separator)) {
			return true
		}
	}
	return false
}
