package store

import (
	"sync"
	"testing"
)

// Not parallel: the compaction generation is process-wide, and a parallel
// test that compacts would move it too.
func TestCompactMovesTheGenerationByTwo(t *testing.T) {
	s := open(t)
	before := CompactionGeneration()
	if err := s.Compact(); err != nil {
		t.Fatal(err)
	}
	if got := CompactionGeneration(); got != before+2 {
		t.Fatalf("generation = %d, want %d", got, before+2)
	}
}

// A failed VACUUM still moves the generation: it started, so a read that
// overlapped it must not trust its cursor.
//
// Not parallel: the compaction generation is process-wide.
func TestCompactFailureStillMovesTheGeneration(t *testing.T) {
	closed := open(t)
	if err := closed.DB.Close(); err != nil {
		t.Fatal(err)
	}
	before := CompactionGeneration()
	if err := closed.Compact(); err == nil {
		t.Fatal("Compact on a closed database succeeded")
	}
	if got := CompactionGeneration(); got != before+2 {
		t.Fatalf("generation = %d, want %d", got, before+2)
	}
}

// Readers of the generation run while compactions run; the race detector
// checks the counter.
//
// Not parallel: the compaction generation is process-wide.
func TestCompactionGenerationIsSafeForConcurrentUse(t *testing.T) {
	s := open(t)
	before := CompactionGeneration()
	var wg sync.WaitGroup
	const compactions = 3
	wg.Add(1)
	go func() {
		defer wg.Done()
		for range compactions {
			if err := s.Compact(); err != nil {
				t.Error(err)
			}
		}
	}()
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			last := CompactionGeneration()
			for range 200 {
				g := CompactionGeneration()
				if g < last {
					t.Errorf("generation went back from %d to %d", last, g)
				}
				last = g
			}
		}()
	}
	wg.Wait()
	if got := CompactionGeneration(); got != before+2*compactions {
		t.Fatalf("generation = %d, want %d", got, before+2*compactions)
	}
}
