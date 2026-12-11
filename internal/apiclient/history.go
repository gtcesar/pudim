package apiclient

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/gtcesar/pudim/internal/product"
	"github.com/gtcesar/pudim/internal/workspace"
)

var userAgent = product.Command

// HistoryEntry is one request that was sent. It records that it
// happened, not what was said: no headers and no bodies, and the URL
// with secret values replaced by their names.
type HistoryEntry struct {
	Time        time.Time `json:"time"`
	ID          string    `json:"id,omitempty"`
	Environment string    `json:"environment,omitempty"`
	Method      string    `json:"method"`
	URL         string    `json:"url"`
	StatusCode  int       `json:"statusCode,omitempty"`
	Millis      int64     `json:"millis,omitempty"`
	Size        int64     `json:"size,omitempty"`
	Error       string    `json:"error,omitempty"`
}

// historyKeep is how many entries survive a trim; the file is trimmed
// when it reaches twice that.
const historyKeep = 500

func (s *Store) historyPath() string {
	return filepath.Join(filepath.Dir(s.base()), "local", "api-history.jsonl")
}

// Record appends a sent request to this machine's history. sendErr is
// the error of a request that got no response.
func (s *Store) Record(id string, sc *Scope, p *Prepared, res *Response, sendErr error) error {
	e := HistoryEntry{Time: time.Now().UTC().Truncate(time.Second), ID: id,
		Environment: sc.Environment, Method: p.Method, URL: p.DisplayURL}
	if res != nil {
		e.StatusCode, e.Millis, e.Size = res.StatusCode, res.Duration.Milliseconds(), res.Size
	}
	if sendErr != nil {
		e.Error = p.Redact(sc, sendErr)
	}
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	if _, err := workspace.LocalDir(s.root); err != nil {
		return err
	}
	f, err := os.OpenFile(s.historyPath(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(line, '\n'))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return s.trimHistory()
}

func (s *Store) trimHistory() error {
	all, err := s.History(0)
	if err != nil || len(all) < 2*historyKeep {
		return err
	}
	var buf bytes.Buffer
	// History returns newest first; the file is oldest first.
	for i := historyKeep - 1; i >= 0; i-- {
		line, err := json.Marshal(all[i])
		if err != nil {
			return err
		}
		buf.Write(line)
		buf.WriteByte('\n')
	}
	return workspace.WriteFile(s.historyPath(), buf.Bytes())
}

// History returns the last n sent requests, newest first; n <= 0 means
// all of them.
func (s *Store) History(n int) ([]HistoryEntry, error) {
	data, err := os.ReadFile(s.historyPath())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var all []HistoryEntry
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		var e HistoryEntry
		// A line cut short by a crash is skipped, not fatal.
		if json.Unmarshal(sc.Bytes(), &e) == nil && e.Method != "" {
			all = append(all, e)
		}
	}
	for i, j := 0, len(all)-1; i < j; i, j = i+1, j-1 {
		all[i], all[j] = all[j], all[i]
	}
	if n > 0 && len(all) > n {
		all = all[:n]
	}
	return all, nil
}

// ClearHistory forgets every sent request.
func (s *Store) ClearHistory() error {
	if err := os.Remove(s.historyPath()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
