package stores

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/store/storetest"
)

func TestStoreCatalogProductionDependencies(t *testing.T) {
	t.Parallel()
	out, err := exec.Command("go", "list", "-deps", ".").CombinedOutput()
	if err != nil {
		t.Fatalf("go list -deps: %v\n%s", err, out)
	}
	for dep := range strings.FieldsSeq(string(out)) {
		switch dep {
		case "github.com/alekzonder/tariboy/internal/image", "github.com/alekzonder/tariboy/internal/store":
			t.Errorf("Store catalog depends on %s", dep)
		}
	}
}

type latestReaderFunc func([]string) (modproto.LatestImagesResponse, error)

func (f latestReaderFunc) LatestImages(_ context.Context, req modproto.LatestImagesRequest) (modproto.LatestImagesResponse, error) {
	return f(req.Names)
}

func TestStoreLatestImagesBatches(t *testing.T) {
	t.Parallel()
	source := t.TempDir()
	names := make([]string, modproto.MaxLatestImages+1)
	for i := range names {
		names[i] = fmt.Sprintf("img%03d", i)
		writeImage(t, source, names[i], "2.0.0")
	}
	writeImage(t, source, "img222 invalid", "3.0.0")

	var batches [][]string
	failed := errors.New("batch failed")
	failLast := false
	reader := latestReaderFunc(func(batch []string) (modproto.LatestImagesResponse, error) {
		batches = append(batches, slices.Clone(batch))
		if failLast && len(batch) == 1 {
			return modproto.LatestImagesResponse{}, failed
		}
		var out modproto.LatestImagesResponse
		for _, name := range batch {
			out.Rows = append(out.Rows, modproto.LatestImage{Name: name, Status: "built", Version: "1.0.0+" + name})
		}
		return out, nil
	})
	catalog := New(storetest.Open(t).DB, t.TempDir(), reader)
	if _, err := catalog.Add(t.Context(), "team", source, ""); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	catalog.Now = func() time.Time { return now }
	got, err := catalog.SetAuto(t.Context(), "team", 1, []string{names[0]})
	if err != nil {
		t.Fatal(err)
	}
	if len(batches) != 2 || !slices.Equal(batches[0], names[:modproto.MaxLatestImages]) || !slices.Equal(batches[1], names[modproto.MaxLatestImages:]) {
		t.Fatalf("unexpected batches %v", batches)
	}
	var want []StoreImage
	for _, name := range names {
		want = append(want, StoreImage{Name: name, Version: "2.0.0", BuiltVersion: "1.0.0+" + name, LatestStatus: "built", UpdateNeeded: true})
		if name == "img222" {
			want = append(want, StoreImage{Name: "img222 invalid", Version: "3.0.0", LatestStatus: "missing"})
		}
	}
	if len(got.Images) != len(want) {
		t.Fatalf("got %d entries, want %d", len(got.Images), len(want))
	}
	for i, item := range got.Images {
		if item != want[i] {
			t.Fatalf("entry %d = %+v, want %+v", i, item, want[i])
		}
	}

	failLast = true
	if detail, err := catalog.Detail(t.Context(), "team"); !errors.Is(err, failed) || len(detail.Images) != 0 {
		t.Fatalf("failed second batch returned %d rows, %v", len(detail.Images), err)
	}
	batches = nil
	catalog.RunAutoCycle(t.Context(), now.Add(time.Minute), func(_ context.Context, selector string) error {
		t.Fatalf("built %s using a partial inventory", selector)
		return nil
	}, nil)
	if len(batches) != 2 {
		t.Fatalf("automatic refresh attempted %d batches, want 2", len(batches))
	}
}

func TestStoreLatestImagesSourceErrors(t *testing.T) {
	t.Parallel()
	source := t.TempDir()
	var rows []modproto.LatestImage
	reader := latestReaderFunc(func(names []string) (modproto.LatestImagesResponse, error) {
		if !slices.Equal(names, []string{"broken", "same"}) {
			t.Fatalf("unexpected image names %q", names)
		}
		return modproto.LatestImagesResponse{Rows: rows}, nil
	})
	catalog := New(storetest.Open(t).DB, t.TempDir(), reader)
	if _, err := catalog.Add(t.Context(), "team", source, ""); err != nil {
		t.Fatal(err)
	}
	if detail, err := catalog.Detail(t.Context(), "team"); err != nil || len(detail.Images) != 0 {
		t.Fatalf("empty inventory = %+v, %v", detail.Images, err)
	}
	writeImage(t, source, "broken", "invalid")
	writeImage(t, source, "same", "2.0.0")
	rows = []modproto.LatestImage{
		{Name: "broken", Status: "error", Error: "unreadable tag"},
		{Name: "same", Status: "built", Version: "2.0.0"},
	}
	detail, err := catalog.Detail(t.Context(), "team")
	if err != nil || len(detail.Images) != 2 {
		t.Fatalf("Detail = %+v, %v", detail.Images, err)
	}
	if got := detail.Images[0]; got.Error == "" || got.Error == got.LatestError || got.LatestStatus != "error" || got.LatestError != "unreadable tag" || got.UpdateNeeded {
		t.Fatalf("source and latest errors = %+v", got)
	}
	if got := detail.Images[1]; got.UpdateNeeded || got.BuiltVersion != got.Version {
		t.Fatalf("unchanged version = %+v", got)
	}
	slices.Reverse(rows)
	if _, err := catalog.Detail(t.Context(), "team"); err == nil {
		t.Fatal("accepted out-of-order results")
	}
}
