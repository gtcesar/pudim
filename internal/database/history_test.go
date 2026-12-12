package database

import (
	"os"
	"testing"
)

func TestHistorySurvivesAFileItCannotRead(t *testing.T) {
	for name, body := range map[string]string{"null": "null", "cut short": `{"x": [{"sql": "selec`, "another shape": `[1, 2]`} {
		s, _ := newStore(t)
		c := &Connection{ID: "shop", Name: "Shop", Driver: SQLite, Database: "shop.db"}
		file := s.historyFile()
		if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := s.Remember(c, HistoryEntry{SQL: "select 1"}); err != nil {
			t.Fatalf("%s: Remember: %v", name, err)
		}
		if h := s.History(c); len(h) != 1 || h[0].SQL != "select 1" {
			t.Errorf("%s: history = %+v", name, h)
		}
		kept, err := os.ReadFile(file + ".unreadable")
		if name == "null" {
			// Nothing was in it: there is nothing to keep.
			continue
		}
		if err != nil || string(kept) != body {
			t.Errorf("%s: what could not be read was not kept aside: %q %v", name, kept, err)
		}
	}
}
