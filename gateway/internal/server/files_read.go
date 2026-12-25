package server

// _acpcode/files/read: one chunk of a project file over the phone's socket (goals plan 22.1, D-166).
//
// The path is checked before the file is opened (browseResolve), the type is checked from the stat, and
// the open is O_NONBLOCK|O_NOFOLLOW, so a FIFO or a device is never waited on. After the open the file must
// be regular and must be the file the path names now (os.SameFile). The etag is an opaque hash of the inode,
// the size and the modification time, so a file replaced by one of the same size still changes it.

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/jsonv"
)

// readParams are the validated arguments of one read.
type readParams struct {
	offset, length int64
	etag           string
}

// readArgs validates offset, length and etag. A length outside 1 to 256 KiB is refused (NFR-24).
func readArgs(params *jsonv.Value) (readParams, *rpcError) {
	out := readParams{length: browseReadMax}
	if v := params.Get("offset"); !v.IsNull() {
		n, ok := v.Int()
		if !ok || n < 0 {
			return out, invalidParams("%s", browseRefusalText["range"])
		}
		out.offset = n
	}
	if v := params.Get("length"); !v.IsNull() {
		n, ok := v.Int()
		if !ok || n < 1 || n > browseReadMax {
			return out, invalidParams("%s", browseRefusalText["range"])
		}
		out.length = n
	}
	if v := params.Get("etag"); !v.IsNull() {
		s, ok := v.StringValue()
		if !ok {
			return out, invalidParams("etag must be a string")
		}
		out.etag = s
	}
	return out, nil
}

// browseEtag is an opaque hash of the file's device, inode, size and modification time.
func browseEtag(info os.FileInfo) string {
	var dev, ino uint64
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		dev, ino = uint64(st.Dev), uint64(st.Ino)
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d:%d:%d:%d", dev, ino, info.Size(), info.ModTime().UnixNano())))
	return hex.EncodeToString(sum[:])
}

// browseMIMETypes is the type the phone shows for common extensions. It is fixed here, so the answer does
// not depend on the host's mime table. Anything else falls back to the host's table, then to octet-stream.
var browseMIMETypes = map[string]string{
	".md": "text/markdown", ".txt": "text/plain", ".log": "text/plain", ".csv": "text/csv", ".tsv": "text/tab-separated-values",
	".json": "application/json", ".yaml": "application/yaml", ".yml": "application/yaml", ".toml": "application/toml",
	".xml": "application/xml", ".html": "text/html", ".htm": "text/html", ".css": "text/css", ".js": "text/javascript",
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp",
	".heic": "image/heic", ".svg": "image/svg+xml", ".pdf": "application/pdf", ".zip": "application/zip",
}

// browseMIME is the type the phone shows for a file, from its extension.
func browseMIME(rel string) string {
	ext := strings.ToLower(filepath.Ext(rel))
	if t, ok := browseMIMETypes[ext]; ok {
		return t
	}
	if t := mime.TypeByExtension(ext); t != "" {
		return t
	}
	return "application/octet-stream"
}

// readFile answers _acpcode/files/read.
func (s *Server) readFile(ctx context.Context, who audit.Who, params *jsonv.Value) (any, *rpcError) {
	p, rerr := s.browseProject(ctx, params)
	if rerr != nil {
		return nil, rerr
	}
	rel, ok := params.Get("path").StringValue()
	if !ok {
		return nil, invalidParams("path must be a string")
	}
	args, rerr := readArgs(params)
	if rerr != nil {
		return nil, rerr
	}

	real, info, reason := browseResolve(p, rel)
	if reason != "" {
		return nil, s.browseRefuse(who, p, rel, reason)
	}
	if !info.Mode().IsRegular() {
		return nil, s.browseRefuse(who, p, rel, "not_regular")
	}
	if info.Size() > browseFileMax {
		return nil, s.browseRefuse(who, p, rel, "too_large")
	}
	// O_NONBLOCK: a FIFO or a device never blocks the open. O_NOFOLLOW: a link swapped in is refused.
	fd, err := syscall.Open(real, syscall.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, s.browseRefuse(who, p, rel, "not_found")
		}
		return nil, s.browseRefuse(who, p, rel, "changed")
	}
	f := os.NewFile(uintptr(fd), real)
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return nil, s.browseRefuse(who, p, rel, "not_regular")
	}
	// The path may have changed since the first check. It must still resolve inside the project, and
	// it must name the file that is open (D-063).
	_, again, reason := browseResolve(p, rel)
	if reason != "" {
		return nil, s.browseRefuse(who, p, rel, reason)
	}
	if !os.SameFile(fi, again) {
		return nil, s.browseRefuse(who, p, rel, "changed")
	}
	if fi.Size() > browseFileMax {
		return nil, s.browseRefuse(who, p, rel, "too_large")
	}

	tag := browseEtag(fi)
	if args.etag != "" && args.etag != tag {
		return nil, &rpcError{Code: rpcBrowseChanged, Message: "the file changed", Data: map[string]string{"reason": "changed"}}
	}
	size := fi.Size()
	content := []byte{}
	eof := true
	if args.offset < size {
		n := min(args.length, size-args.offset)
		buf := make([]byte, n)
		got, err := io.ReadFull(io.NewSectionReader(f, args.offset, n), buf)
		if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, &rpcError{Code: rpcInternal, Message: "cannot read the file"}
		}
		if int64(got) < n {
			// The file got shorter while it was read: the bytes no longer match the etag.
			return nil, &rpcError{Code: rpcBrowseChanged, Message: "the file changed", Data: map[string]string{"reason": "changed"}}
		}
		content = buf[:got]
		eof = args.offset+int64(got) >= size
	}
	if args.offset == 0 {
		s.audit.Log("file_read", with(who, audit.Fields{Project: p.ID, Path: rel}))
	}
	return map[string]any{
		"contentBase64": base64.StdEncoding.EncodeToString(content),
		"offset":        args.offset,
		"size":          size,
		"etag":          tag,
		"eof":           eof,
		"mime":          browseMIME(rel),
		"modified":      browseTime(fi),
	}, nil
}
