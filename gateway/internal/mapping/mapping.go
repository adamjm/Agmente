package mapping

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// maxMappingBytes caps one mapping file (the Parse input).
const maxMappingBytes = 64 * 1024

// Dir is the folder of mapping files under the gateway's state folder (docs/design/productivity-area-plan.md).
func Dir(stateDir string) string {
	return filepath.Join(stateDir, "productivity", "mappings")
}

// Parse reads one mapping. It is strict: an unknown field, a second JSON value, or a missing
// required key is refused. A read needs a tool and the fields "id" and "title"; an events read
// also needs "start". The only write keys are "task_add" and "task_done".
func Parse(data []byte) (Mapping, error) {
	var m Mapping
	if len(data) > maxMappingBytes {
		return m, errors.New("mapping is larger than 64 KiB")
	}
	if trimmed := bytes.TrimSpace(data); len(trimmed) == 0 || trimmed[0] != '{' {
		return m, errors.New("mapping must be one JSON object")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	dec.UseNumber() // large numbers in args must reach the tool as written
	if err := dec.Decode(&m); err != nil {
		return Mapping{}, fmt.Errorf("mapping is not valid: %v", err)
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); err != io.EOF {
		return Mapping{}, errors.New("mapping must be one JSON object")
	}
	if m.Events != nil {
		if err := checkRead("events", m.Events, true); err != nil {
			return Mapping{}, err
		}
	}
	if m.Tasks != nil {
		if err := checkRead("tasks", m.Tasks, false); err != nil {
			return Mapping{}, err
		}
	}
	if m.Messages != nil {
		if err := checkRead("messages", m.Messages, false); err != nil {
			return Mapping{}, err
		}
	}
	for key, w := range m.Writes {
		if key != "task_add" && key != "task_done" {
			return Mapping{}, fmt.Errorf("write %q is not a known write (task_add or task_done)", key)
		}
		if strings.TrimSpace(w.Tool) == "" {
			return Mapping{}, fmt.Errorf("write %q needs a tool", key)
		}
	}
	return m, nil
}

func checkRead(name string, r *Read, events bool) error {
	if strings.TrimSpace(r.Tool) == "" {
		return fmt.Errorf("%s needs a tool", name)
	}
	if r.Fields["id"] == "" || r.Fields["title"] == "" {
		return fmt.Errorf("%s needs the fields id and title", name)
	}
	if events && r.Fields["start"] == "" {
		return errors.New("events needs the field start")
	}
	return nil
}

// Expand returns a copy of args with each whole-string placeholder "{name}" replaced by values[name].
// Only a whole string is replaced; text around a placeholder is left alone. A key whose placeholder
// has no value, or an empty one, is dropped, and so is an array element of that kind. Nested maps
// and arrays are expanded the same way. The input is not changed.
func Expand(args map[string]any, values map[string]string) map[string]any {
	out := make(map[string]any, len(args))
	for k, v := range args {
		if nv, keep := expandValue(v, values); keep {
			out[k] = nv
		}
	}
	return out
}

func expandValue(v any, values map[string]string) (any, bool) {
	switch t := v.(type) {
	case string:
		name, ok := placeholder(t)
		if !ok {
			return t, true
		}
		val := values[name]
		if val == "" {
			return nil, false
		}
		return val, true
	case map[string]any:
		return Expand(t, values), true
	case []any:
		out := make([]any, 0, len(t))
		for _, e := range t {
			if ne, keep := expandValue(e, values); keep {
				out = append(out, ne)
			}
		}
		return out, true
	default:
		return t, true
	}
}

// placeholder reports the name in a whole-string "{name}".
func placeholder(s string) (string, bool) {
	if len(s) < 3 || s[0] != '{' || s[len(s)-1] != '}' {
		return "", false
	}
	name := s[1 : len(s)-1]
	if strings.ContainsAny(name, "{}") || strings.TrimSpace(name) == "" {
		return "", false
	}
	return name, true
}

// validID reports whether id is 32 lowercase hex digits, the form of a gateway MCP server id.
func validID(id string) bool {
	if len(id) != 32 {
		return false
	}
	for _, c := range id {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// Load reads dir/<serverID>.json. A missing file is not an error: it returns false.
func Load(dir, serverID string) (Mapping, bool, error) {
	if !validID(serverID) {
		return Mapping{}, false, errors.New("the server id is not valid")
	}
	data, err := os.ReadFile(filepath.Join(dir, serverID+".json"))
	if errors.Is(err, fs.ErrNotExist) {
		return Mapping{}, false, nil
	}
	if err != nil {
		return Mapping{}, false, errors.New("cannot read the mapping")
	}
	m, err := Parse(data)
	if err != nil {
		return Mapping{}, false, err
	}
	return m, true, nil
}

// Save validates data with Parse and writes it as dir/<serverID>.json. The write is atomic (a temp
// file in the same folder, fsynced, then renamed), the file is 0600 and the folder 0700.
func Save(dir, serverID string, data []byte) error {
	if !validID(serverID) {
		return errors.New("the server id is not valid")
	}
	if _, err := Parse(data); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return errors.New("cannot create the mappings folder")
	}
	name := serverID + ".json"
	f, err := os.CreateTemp(dir, "."+name+".*.tmp")
	if err != nil {
		return errors.New("cannot write the mapping")
	}
	tmp := f.Name()
	fail := func(msg string) error {
		_ = f.Close()
		_ = os.Remove(tmp)
		return errors.New(msg)
	}
	if _, err := f.Write(data); err != nil {
		return fail("cannot write the mapping")
	}
	if err := f.Sync(); err != nil {
		return fail("cannot write the mapping")
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return errors.New("cannot write the mapping")
	}
	if err := os.Rename(tmp, filepath.Join(dir, name)); err != nil {
		_ = os.Remove(tmp)
		return errors.New("cannot write the mapping")
	}
	return nil
}

// Delete removes dir/<serverID>.json. A missing file is not an error.
func Delete(dir, serverID string) error {
	if !validID(serverID) {
		return errors.New("the server id is not valid")
	}
	err := os.Remove(filepath.Join(dir, serverID+".json"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return errors.New("cannot delete the mapping")
	}
	return nil
}
