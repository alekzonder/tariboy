package store

import (
	"fmt"
	"sync/atomic"
)

// compactionGeneration counts the compactions of the daemon database in this
// process: Compact adds one before VACUUM starts and one after it ends. VACUUM
// may renumber the rowids of a table without an INTEGER PRIMARY KEY, so a
// reader that pages such a table by rowid compares the generation across its
// pages to notice that its cursor no longer means the same row.
var compactionGeneration atomic.Uint64

// CompactionGeneration returns the compaction generation of this process. It
// changes when a compaction starts and when it ends; it is safe for
// concurrent use.
func CompactionGeneration() uint64 { return compactionGeneration.Load() }

// Compact runs VACUUM on the daemon database. The generation moves before the
// statement starts and after it ends, a failed VACUUM included, so a read that
// overlaps a running compaction also sees a change. It is the only plain
// VACUUM of the daemon; VACUUM INTO does not change the source and does not
// count.
func (s *Store) Compact() error {
	compactionGeneration.Add(1)
	defer compactionGeneration.Add(1)
	if _, err := s.DB.Exec(`VACUUM`); err != nil {
		return fmt.Errorf("vacuum: %w", err)
	}
	return nil
}
