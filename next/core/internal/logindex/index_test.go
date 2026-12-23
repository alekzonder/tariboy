package logindex

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTailDuringWrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stdout")
	w, err := Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	for range 4 {
		if _, err := w.Write([]byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	f, err := os.Open(path + ".idx")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal(info, err)
	}
	if _, err := w.index.Write([]byte{1}); err != nil {
		t.Fatal(err)
	}
	r, err := Tail(f, 2)
	if err != nil {
		t.Fatal(err)
	}
	// New records can push older offsets out of the window between reading raw bytes and opening the index.
	for offset := int64(0); offset < 5; offset++ {
		stamp, err := r.At(offset)
		if err != nil || stamp.IsZero() != (offset < 2 || offset == 4) {
			t.Fatal(offset, stamp, err)
		}
	}
}

func TestIndexFailurePreservesOutput(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stdout")
	w, err := Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	for i, chunk := range []string{"a", "bc", "d"} {
		if i == 1 {
			if err := w.index.Close(); err != nil {
				t.Fatal(err)
			}
		}
		if n, err := w.Write([]byte(chunk)); err != nil || n != len(chunk) {
			t.Fatal(n, err)
		}
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "abcd" {
		t.Fatal(string(data), err)
	}
	f, err := os.Open(path + ".idx")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	r, err := Tail(f, 4)
	if err != nil {
		t.Fatal(err)
	}
	for i := range int64(4) {
		if stamp, err := r.At(i); err != nil || stamp.IsZero() != (i > 0) {
			t.Fatal(i, stamp, err)
		}
	}
}
