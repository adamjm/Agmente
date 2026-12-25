package server

// Browsing a project's files over the phone's own socket (goals plan 22.1, D-166, FR-86, NFR-24).
//
//   _acpcode/files/list {projectId, path?, cursor?}          -> {path, entries, nextCursor?, truncated?}
//   _acpcode/files/read {projectId, path, offset?, length?, etag?} -> {contentBase64, offset, size, etag, eof, mime, modified}
//   _acpcode/artifacts/list {sessionId | runId}              -> {projectId, artifacts, truncated?}  (artifacts.go)
//
// All three are answered by the gateway itself and start no agent. They only read. The path rules are
// the signed-URL rules of files.go (D-063) without the type list, plus .git at any depth. Nothing under a
// folder on the deny-list is listed or read.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/jsonv"
	"acpcode/gateway/internal/store"
)

const (
	rpcBrowseChanged = -32001 // the file changed since the etag the phone holds (D-166)
	browseListPage   = 500    // entries per folder page (NFR-24)
	browseListCap    = 20000  // entries read from one folder before the listing is cut (D-166)
	browseReadMax    = 256 << 10
	browseFileMax    = 100 << 20 // a readable file is at most 100 MiB (NFR-24)
	browseTimeFormat = "2006-01-02T15:04:05.000Z"
)

// browseRefusalText is what the phone sees for a refused list or read (a fixed set, as files.go).
var browseRefusalText = map[string]string{
	"path":         "path must be relative to the project, with no \"..\", \".\" or empty part and no control characters",
	"git":          "the .git folder is never listed or read",
	"secret":       "this is on the secret deny-list",
	"outside_root": "path resolves outside the project folder",
	"not_found":    "file does not exist",
	"not_dir":      "path is not a folder",
	"not_regular":  "path is not a regular file",
	"too_large":    "file is larger than 100 MiB",
	"changed":      "the file changed while it was read",
	"range":        "length must be 1 to 262144 and offset must be 0 or more",
	"cursor":       "cursor is not valid",
}

// browseEntry is one line of a folder listing. Size is null for a folder and for a hidden entry.
type browseEntry struct {
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Size     *int64 `json:"size"`
	Modified string `json:"modified"`
	Hidden   bool   `json:"hidden,omitempty"`
}

// browseCursor is the opaque position of a listing: the last entry of the previous page.
type browseCursor struct {
	Dir  bool   `json:"d"`
	Name string `json:"n"`
}

// hasGitPart is true when any component of a project-relative path is .git, in any case.
func hasGitPart(rel string) bool {
	for _, part := range strings.Split(rel, "/") {
		if strings.EqualFold(part, ".git") {
			return true
		}
	}
	return false
}

// browseResolve resolves a project-relative path for listing or reading. It returns the realpath and the
// file info of the target, or a refusal reason from the fixed set above. It runs the D-063 checks: the
// syntax, the deny-list on the path, and again on the place the path really is after symbolic links, and
// containment in the project. A .git part is refused at any depth.
func browseResolve(p *store.Project, rel string) (string, os.FileInfo, string) {
	if !validRelPath(rel) {
		return "", nil, "path"
	}
	if hasGitPart(rel) {
		return "", nil, "git"
	}
	if isSecretFor(p.DenyPaths, rel) {
		return "", nil, "secret"
	}
	root, err := realpath(p.Path)
	if err != nil {
		return "", nil, "not_found"
	}
	real, err := realpath(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		return "", nil, "not_found"
	}
	if !isInsideRoots(real, []string{root}) {
		return "", nil, "outside_root"
	}
	inner, err := filepath.Rel(root, real)
	if err != nil {
		return "", nil, "outside_root"
	}
	inner = filepath.ToSlash(inner)
	if hasGitPart(inner) {
		return "", nil, "git"
	}
	if isSecretFor(p.DenyPaths, inner) {
		return "", nil, "secret"
	}
	info, err := os.Stat(real)
	if err != nil {
		return "", nil, "not_found"
	}
	return real, info, ""
}

// browseRefuse writes the audit line for a refused list or read and returns the phone's answer.
func (s *Server) browseRefuse(who audit.Who, p *store.Project, rel, reason string) *rpcError {
	f := audit.Fields{Project: p.ID, Reason: reason}
	if validRelPath(rel) {
		f.Path = rel
	}
	s.audit.Log("file_refused", with(who, f))
	return invalidParams("%s", browseRefusalText[reason])
}

// serveFileBrowse answers the three browse methods. handled is false for any other method.
func (s *Server) serveFileBrowse(ctx context.Context, who audit.Who, method string, params *jsonv.Value) (result any, rerr *rpcError, handled bool) {
	switch method {
	case "_acpcode/files/list":
		result, rerr = s.listFolder(ctx, who, params)
	case "_acpcode/files/read":
		result, rerr = s.readFile(ctx, who, params)
	case "_acpcode/artifacts/list":
		result, rerr = s.artifactsList(ctx, params)
	default:
		return nil, nil, false
	}
	return result, rerr, true
}

// browseProject reads the projectId a browse request names.
func (s *Server) browseProject(ctx context.Context, params *jsonv.Value) (*store.Project, *rpcError) {
	pid, ok := params.Get("projectId").StringValue()
	if !ok || pid == "" {
		return nil, invalidParams("projectId is required")
	}
	p, err := s.store.ProjectByID(ctx, pid)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read projects"}
	}
	if p == nil {
		return nil, invalidParams("unknown project")
	}
	return p, nil
}

// browseItem is an entry with the fields the sort and the cursor need.
type browseItem struct {
	entry browseEntry
	dir   bool
}

// browseLess orders folders first, then names, both by byte order.
func browseLess(a, b browseItem) int {
	if a.dir != b.dir {
		if a.dir {
			return -1
		}
		return 1
	}
	return strings.Compare(a.entry.Name, b.entry.Name)
}

// listFolder answers _acpcode/files/list. The folder is read in chunks, so at most browseListCap names are
// held. Each entry is looked at through an os.Root of the folder, so a link cannot take the listing out of
// it. A link is followed only into the project and only when its target is not secret; otherwise it is left
// out. A secret entry is listed as hidden with no size, and nothing under a secret folder is read.
func (s *Server) listFolder(ctx context.Context, who audit.Who, params *jsonv.Value) (any, *rpcError) {
	p, rerr := s.browseProject(ctx, params)
	if rerr != nil {
		return nil, rerr
	}
	rel, ok := params.Get("path").StringValue()
	if !ok && !params.Get("path").IsNull() {
		return nil, invalidParams("path must be a string")
	}
	var real string
	if rel == "" {
		r, err := realpath(p.Path)
		if err != nil {
			return nil, s.browseRefuse(who, p, rel, "not_found")
		}
		real = r
	} else {
		r, info, reason := browseResolve(p, rel)
		if reason != "" {
			return nil, s.browseRefuse(who, p, rel, reason)
		}
		if !info.IsDir() {
			return nil, s.browseRefuse(who, p, rel, "not_dir")
		}
		real = r
	}
	root, err := realpath(p.Path)
	if err != nil {
		return nil, s.browseRefuse(who, p, rel, "not_found")
	}
	dir, err := os.OpenRoot(real)
	if err != nil {
		return nil, s.browseRefuse(who, p, rel, "not_found")
	}
	defer dir.Close()
	names, truncated, err := readNames(dir)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read the folder"}
	}

	// The folder's own place in the project: it differs from rel when rel goes through a link, and
	// an anchored deny entry names the real place.
	inner, err := filepath.Rel(root, real)
	if err != nil {
		return nil, s.browseRefuse(who, p, rel, "outside_root")
	}
	if inner = filepath.ToSlash(inner); inner == "." {
		inner = ""
	}
	items := []browseItem{}
	for _, name := range names {
		if it, ok := s.browseChild(p, dir, root, rel, inner, name); ok {
			items = append(items, it)
		}
	}
	slices.SortFunc(items, browseLess)

	if raw, ok := params.Get("cursor").StringValue(); ok && raw != "" {
		after, ok := decodeBrowseCursor(raw)
		if !ok {
			return nil, invalidParams("%s", browseRefusalText["cursor"])
		}
		i := 0
		for i < len(items) && browseLess(items[i], browseItem{dir: after.Dir, entry: browseEntry{Name: after.Name}}) <= 0 {
			i++
		}
		items = items[i:]
	} else if !params.Get("cursor").IsNull() {
		return nil, invalidParams("%s", browseRefusalText["cursor"])
	}

	out := map[string]any{"path": rel}
	page := items
	if len(page) > browseListPage {
		page = page[:browseListPage]
		last := page[len(page)-1]
		out["nextCursor"] = encodeBrowseCursor(browseCursor{Dir: last.dir, Name: last.entry.Name})
	}
	entries := make([]browseEntry, 0, len(page))
	for _, it := range page {
		entries = append(entries, it.entry)
	}
	out["entries"] = entries
	if truncated {
		out["truncated"] = true
	}
	return out, nil
}

// readNames reads the names of an open folder, at most browseListCap of them. truncated is true when the
// folder holds more.
func readNames(dir *os.Root) (names []string, truncated bool, err error) {
	f, err := dir.Open(".")
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	for {
		chunk, rerr := f.Readdirnames(1024)
		names = append(names, chunk...)
		if len(names) > browseListCap {
			return names[:browseListCap], true, nil
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				return names, false, nil
			}
			return nil, false, rerr
		}
	}
}

// browseChild returns the listing line for one name of a folder, or false when it is left out: a name
// that is .git, a link that leaves the project or names a secret, or a special file.
func (s *Server) browseChild(p *store.Project, dir *os.Root, root, rel, inner, name string) (browseItem, bool) {
	if strings.EqualFold(name, ".git") {
		return browseItem{}, false
	}
	childRel := name
	if rel != "" {
		childRel = rel + "/" + name
	}
	info, err := dir.Lstat(name)
	if err != nil {
		return browseItem{}, false
	}
	if isSecretFor(p.DenyPaths, childRel) || isSecretFor(p.DenyPaths, path.Join(inner, name)) {
		kind := "file"
		if info.IsDir() {
			kind = "dir"
		}
		return browseItem{dir: info.IsDir(), entry: browseEntry{Name: name, Kind: kind, Modified: browseTime(info), Hidden: true}}, true
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := realpath(filepath.Join(root, filepath.FromSlash(childRel)))
		if err != nil {
			return browseItem{}, false
		}
		inner, err := filepath.Rel(root, target)
		if err != nil || !isInsideRoots(target, []string{root}) {
			return browseItem{}, false
		}
		inner = filepath.ToSlash(inner)
		if hasGitPart(inner) || isSecretFor(p.DenyPaths, inner) {
			return browseItem{}, false
		}
		info, err = os.Stat(target)
		if err != nil {
			return browseItem{}, false
		}
	}
	switch {
	case info.IsDir():
		return browseItem{dir: true, entry: browseEntry{Name: name, Kind: "dir", Modified: browseTime(info)}}, true
	case info.Mode().IsRegular():
		size := info.Size()
		return browseItem{entry: browseEntry{Name: name, Kind: "file", Size: &size, Modified: browseTime(info)}}, true
	}
	return browseItem{}, false
}

// browseTime is a modification time as the phone reads it: RFC 3339, UTC, milliseconds.
func browseTime(info os.FileInfo) string {
	return info.ModTime().UTC().Format(browseTimeFormat)
}

func encodeBrowseCursor(c browseCursor) string {
	raw, _ := json.Marshal(c) // two plain fields cannot fail to encode
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeBrowseCursor(s string) (browseCursor, bool) {
	var c browseCursor
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || json.Unmarshal(raw, &c) != nil || c.Name == "" {
		return browseCursor{}, false
	}
	return c, true
}
