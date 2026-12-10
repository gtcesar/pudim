package permissions

import (
	"bufio"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Outcome is how the permission check for one call ended.
type Outcome string

const (
	// Allowed: the policy permitted it without asking.
	Allowed Outcome = "allowed"
	// Approved: the policy said ask, and the user said yes.
	Approved Outcome = "approved"
	// Declined: the policy said ask, and the user did not say yes.
	Declined Outcome = "declined"
	// Denied: the policy refused it, or no one could be asked.
	Denied Outcome = "denied"
)

// Entry is one MCP tool call in the audit log.
type Entry struct {
	Time      time.Time `json:"time"`
	Workspace string    `json:"workspace"`
	// Client is the name and version the MCP client reported for itself.
	// It is a claim, not an authenticated identity.
	Client string `json:"client,omitempty"`
	Tool   string `json:"tool"`
	Class  Class  `json:"class"`
	// Params holds the arguments worth recording. Tools choose what goes
	// here; values that could be secrets are never included.
	Params  map[string]any `json:"params,omitempty"`
	Outcome Outcome        `json:"outcome"`
	// Status is "ok", "failed" (the tool ran and reported failure) or
	// "error" (it could not run); empty when the call was not permitted.
	Status     string `json:"status,omitempty"`
	Error      string `json:"error,omitempty"`
	DurationMS int64  `json:"durationMs"`
}

// maxLogSize is when the log is rotated; one previous file is kept.
const maxLogSize = 4 << 20

// Log is an append-only JSON-lines audit log.
type Log struct {
	path string
	mu   sync.Mutex
}

// NewLog returns a log backed by the file at path.
func NewLog(path string) *Log { return &Log{path: path} }

// Append writes one entry. Each entry is a single write of one line, so
// concurrent servers appending to the same file do not interleave.
func (l *Log) Append(e Entry) error {
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	if err := os.MkdirAll(filepath.Dir(l.path), 0o700); err != nil {
		return err
	}
	if info, err := os.Stat(l.path); err == nil && info.Size() > maxLogSize {
		// Best effort: failing to rotate must not stop the entry.
		_ = os.Rename(l.path, l.path+".1")
	}
	f, err := os.OpenFile(l.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(append(line, '\n'))
	cerr := f.Close()
	if werr != nil {
		return werr
	}
	return cerr
}

// Tail returns up to n of the most recent entries, oldest first. With a
// non-empty workspace only that workspace's entries count. Lines that do not
// parse are skipped: one damaged line must not hide the rest.
func (l *Log) Tail(n int, workspace string) ([]Entry, error) {
	f, err := os.Open(l.path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var entries []Entry
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		var e Entry
		if json.Unmarshal(sc.Bytes(), &e) != nil {
			continue
		}
		if workspace != "" && e.Workspace != workspace {
			continue
		}
		entries = append(entries, e)
		// Keep memory bounded while scanning a large file.
		if n > 0 && len(entries) > 2*n {
			entries = append(entries[:0], entries[len(entries)-n:]...)
		}
	}
	if n > 0 && len(entries) > n {
		entries = entries[len(entries)-n:]
	}
	return entries, sc.Err()
}
