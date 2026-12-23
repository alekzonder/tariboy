package cli

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/alekzonder/tariboy/next/libs/moduleproto"
)

var update = flag.Bool("update", false, "rewrite the package manifest")

func TestManifest(t *testing.T) {
	m := Manifest()
	generated, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	generated = append(generated, '\n')
	if _, err := moduleproto.Decode(bytes.NewReader(generated), m.Permissions); err != nil {
		t.Fatal(err)
	}
	const path = "../../module.json"
	if *update {
		if err := os.WriteFile(path, generated, 0644); err != nil {
			t.Fatal(err)
		}
	}
	if data, err := os.ReadFile(path); err != nil || !bytes.Equal(data, generated) {
		t.Fatal("run go test ./internal/cli -run TestManifest -update")
	}
}

func TestOperatorAndBrokenEnvironment(t *testing.T) {
	for _, key := range markers {
		value, set := os.LookupEnv(key)
		if set {
			t.Setenv(key, value)
			os.Unsetenv(key)
		}
	}
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	if err := os.WriteFile(filepath.Join(dir, "tariboy"), []byte(`#!/bin/sh
echo "$@" >> "$PATH/calls"
if [ "$2" = show ]; then echo '{"version":7}'; fi
`), 0700); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := Run(t.Context(), []string{"update", "DEV-1", "--title", "$(no)", "--importance=-9"}, &out); err != nil {
		t.Fatal(err)
	}
	for _, key := range markers {
		t.Setenv(key, "")
		if err := Run(t.Context(), []string{"list"}, &out); err == nil {
			t.Fatal(key)
		}
		os.Unsetenv(key)
	}
	data, err := os.ReadFile(filepath.Join(dir, "calls"))
	if err != nil || string(data) != "tasks show DEV-1 --json\ntasks update DEV-1 --title $(no) --importance=-9 --expected-version=7\n" {
		t.Fatalf("calls %s: %v", data, err)
	}
}
