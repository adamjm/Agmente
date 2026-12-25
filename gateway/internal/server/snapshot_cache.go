package server

// The start-snapshot hash cache (docs/design/goals-build-plan.md, phase 23; NFR-26; T-120).
//
// A snapshot hashes every file of the project, so an unchanged 10,000-file project used to cost
// 10,000 hash-object inputs a turn. The cache keeps, per project and path, the hash of a file with
// its stamp: size, modification time, change time, inode and the executable bit. A file whose stamp
// is the same is not read again.
//
// A stamp can match a changed file in two ways, and both are closed:
//   - A file changed and its modification time restored (utimes) still changes its change time,
//     which no program can set back, so the change time is part of the stamp.
//   - A file changed in the same timestamp tick as it was hashed matches its own stamp. An entry is
//     kept only when the file was last changed at least snapshotRacyWindow before it was hashed (git
//     calls this the racy window). A younger file is hashed again next time.
// The cache is memory only and holds no content. It is bounded per project and dropped with the
// project; when a tree cannot be built from it, the caller drops it and takes the full snapshot.

import (
	"os"
	"sync"
	"time"
)

const (
	// snapshotCacheMax bounds the entries of one project. A project with more regular files than
	// this is cached until the bound, then the project's cache starts again.
	snapshotCacheMax = 200000
	// snapshotRacyWindow is how old a file must be, against its own times, to be trusted from cache.
	snapshotRacyWindow = 2 * time.Second
)

// fileStamp is what the cache compares. ok is false when a stamp cannot be made, so the file is
// always hashed.
type fileStamp struct {
	size  int64
	mtime int64
	ctime int64
	ino   uint64
	exec  bool
	ok    bool
}

// stampOf reads a file's stamp from its lstat result.
func stampOf(info os.FileInfo) fileStamp {
	ctime, ino, ok := statTimes(info)
	return fileStamp{
		size:  info.Size(),
		mtime: info.ModTime().UnixNano(),
		ctime: ctime,
		ino:   ino,
		exec:  info.Mode()&0o111 != 0,
		ok:    ok,
	}
}

type cachedHash struct {
	stamp fileStamp
	hash  string
}

// snapshotCache is the per-project hash cache. The zero value is ready to use.
type snapshotCache struct {
	mu       sync.Mutex
	projects map[string]map[string]cachedHash
}

// get returns the cached hash of a file when its stamp is unchanged.
func (c *snapshotCache) get(projectID, rel string, st fileStamp) (string, bool) {
	if !st.ok {
		return "", false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.projects[projectID][rel]
	if !ok || e.stamp != st {
		return "", false
	}
	return e.hash, true
}

// put stores the hash of a file that was read at hashedAt. A file changed within the racy window
// before hashedAt is not stored, and its old entry is removed.
func (c *snapshotCache) put(projectID, rel string, st fileStamp, hash string, hashedAt time.Time) {
	if !st.ok {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.projects == nil {
		c.projects = map[string]map[string]cachedHash{}
	}
	entries := c.projects[projectID]
	if entries == nil {
		entries = map[string]cachedHash{}
		c.projects[projectID] = entries
	}
	racy := hashedAt.Sub(time.Unix(0, st.mtime)) < snapshotRacyWindow || hashedAt.Sub(time.Unix(0, st.ctime)) < snapshotRacyWindow
	if racy {
		delete(entries, rel)
		return
	}
	if _, present := entries[rel]; !present && len(entries) >= snapshotCacheMax {
		entries = map[string]cachedHash{} // bounded: start this project's cache again
		c.projects[projectID] = entries
	}
	entries[rel] = cachedHash{stamp: st, hash: hash}
}

// drop removes one project's cache. Called when the tree cannot be built from it, and when the
// project goes.
func (c *snapshotCache) drop(projectID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.projects, projectID)
}

// size is the number of cached entries of a project (for tests and the bound).
func (c *snapshotCache) size(projectID string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.projects[projectID])
}
