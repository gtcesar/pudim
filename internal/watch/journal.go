package watch

import "sync"

// journalKeep is how many changes a journal holds. An agent that asks
// less often than that many changes apart is told that some are missing.
const journalKeep = 2000

// Journal keeps the latest changes of a project so that somebody who
// was not listening can ask what happened since they last looked.
type Journal struct {
	mu      sync.Mutex
	entries []Change
	next    int // the number the next change gets; they start at 1
}

// Add records a batch, as Start's onChange.
func (j *Journal) Add(changes []Change) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.entries = append(j.entries, changes...)
	j.next += len(changes)
	if over := len(j.entries) - journalKeep; over > 0 {
		j.entries = append([]Change(nil), j.entries[over:]...)
	}
}

// Since returns the changes after cursor, oldest first, and the cursor
// to ask with next time. missed reports that changes between the two
// were dropped: the caller should not assume it knows the state of any
// file. A cursor of 0 asks for everything still held, and one from
// another run of the program, being ahead of this one, gets the same.
func (j *Journal) Since(cursor int) (changes []Change, next int, missed bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	oldest := j.next - len(j.entries)
	if cursor > j.next {
		cursor, missed = 0, true
	}
	if cursor < oldest {
		missed = missed || cursor > 0 || oldest > 0
		cursor = oldest
	}
	return append([]Change(nil), j.entries[cursor-oldest:]...), j.next, missed
}
