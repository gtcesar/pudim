package database

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/gtcesar/pudim/internal/workspace"
)

// historyMu keeps two consoles of this program from reading the file,
// each adding its statement, and one writing over the other's. Another
// program (pudim db query while the window is open) is not kept out:
// the file is replaced whole, so it is never half written, but of two
// statements written in the same instant one can be lost.
var historyMu sync.Mutex

// History is the statements somebody ran on a connection, newest first.
// It is kept in the user's own configuration directory, never with the
// project: what was typed against a database is nobody else's, and
// data may be in it.

// HistoryEntry is one statement that was run.
type HistoryEntry struct {
	SQL string    `json:"sql"`
	At  time.Time `json:"at"`
	// Error is what the server answered when it refused.
	Error     string `json:"error,omitempty"`
	ElapsedMS int64  `json:"elapsedMs,omitempty"`
}

const (
	// historyKeep is how many statements a connection's history holds.
	historyKeep = 200
	// historyMax is the longest statement kept: a pasted dump is not
	// something to find again in a list.
	historyMax = 20000
)

func (s *Store) historyFile() string {
	if s.global == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(s.global), "history.json")
}

// readHistory never returns nil. A file that does not parse is moved
// aside, not written over: the history starts again and what was there
// can still be looked at.
func (s *Store) readHistory() map[string][]HistoryEntry {
	all := map[string][]HistoryEntry{}
	path := s.historyFile()
	data, err := os.ReadFile(path)
	if err != nil {
		return all
	}
	if err := json.Unmarshal(data, &all); err != nil {
		os.Rename(path, path+".unreadable")
		return map[string][]HistoryEntry{}
	}
	if all == nil { // the file said "null"
		all = map[string][]HistoryEntry{}
	}
	return all
}

func (s *Store) writeHistory(all map[string][]HistoryEntry) error {
	path := s.historyFile()
	if path == "" {
		return nil
	}
	data, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	// Written beside and renamed: a file cut short would read as no
	// history at all, and the next statement would write that down.
	return workspace.WriteFileMode(path, data, 0o600)
}

// History lists what was run on a connection, newest first.
func (s *Store) History(c *Connection) []HistoryEntry {
	historyMu.Lock()
	defer historyMu.Unlock()
	return s.readHistory()[s.secretKey(c, "history")]
}

// secret says a statement carries a password: such a statement is not
// written anywhere.
func secret(stmt string) bool {
	for _, w := range words(stmt, MySQL) {
		if w == "PASSWORD" || w == "IDENTIFIED" || w == "SECRET" || w == "CREDENTIAL" {
			return true
		}
	}
	return false
}

// Remember adds a statement to a connection's history. A statement that
// sets a password is left out, and so is one too long to be worth
// finding again; running the newest one again does not repeat it.
func (s *Store) Remember(c *Connection, e HistoryEntry) error {
	if e.SQL == "" || len(e.SQL) > historyMax || secret(e.SQL) {
		return nil
	}
	if e.At.IsZero() {
		e.At = time.Now()
	}
	historyMu.Lock()
	defer historyMu.Unlock()
	all := s.readHistory()
	key := s.secretKey(c, "history")
	list := all[key]
	if len(list) > 0 && list[0].SQL == e.SQL {
		list = list[1:]
	}
	list = append([]HistoryEntry{e}, list...)
	if len(list) > historyKeep {
		list = list[:historyKeep]
	}
	all[key] = list
	return s.writeHistory(all)
}

// ForgetHistory empties a connection's history.
func (s *Store) ForgetHistory(c *Connection) error {
	historyMu.Lock()
	defer historyMu.Unlock()
	all := s.readHistory()
	delete(all, s.secretKey(c, "history"))
	return s.writeHistory(all)
}
