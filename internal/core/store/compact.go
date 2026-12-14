package store

import (
	"fmt"
	"sync"
)

// VACUUM may renumber rowids. A cursor can span the renumbering even
// when both pages see the same generation, if a compaction is active.
var compactions struct {
	sync.Mutex
	generation uint64
	active     int
}

// CompactionState returns one snapshot of the process-wide generation and
// number of outstanding Compact calls. Overlapping calls can make the
// generation even while a compaction is running.
func CompactionState() (generation uint64, active int) {
	compactions.Lock()
	defer compactions.Unlock()
	return compactions.generation, compactions.active
}

// CompactionGeneration changes when a compaction starts and when it ends.
func CompactionGeneration() uint64 {
	gen, _ := CompactionState()
	return gen
}

func changeCompaction(delta int) {
	compactions.Lock()
	compactions.generation++
	compactions.active += delta
	compactions.Unlock()
}

// Compact runs VACUUM on the daemon database. The generation moves before
// the statement starts and after it ends, a failed VACUUM included. It is
// the only plain VACUUM of the daemon. VACUUM INTO leaves the source intact.
func (s *Store) Compact() error {
	changeCompaction(1)
	defer changeCompaction(-1)
	if _, err := s.DB.Exec(`VACUUM`); err != nil {
		return fmt.Errorf("vacuum: %w", err)
	}
	return nil
}
