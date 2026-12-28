package cli

import (
	"bytes"
	"strings"
	"testing"
)

func TestRegistryLoginInput(t *testing.T) {
	var buf bytes.Buffer
	err := Run(t.Context(), []string{"help", "registry", "login"}, nil, &buf, &buf)
	if err != nil || !strings.Contains(buf.String(), "--password-stdin") {
		t.Fatal(buf.String(), err)
	}
	buf.Reset()
	if err = Run(t.Context(), []string{"registry", "login", "ghcr.io", "--password", "TEST_PRIVATE"}, nil, &buf, &buf); err == nil || strings.Contains(buf.String(), "TEST_PRIVATE") {
		t.Fatal("unsafe password flag")
	}
	for _, input := range []string{"", "\n", strings.Repeat("x", 8193)} {
		if err := registryInput(map[string]any{"username": "bob", "password_stdin": true}, strings.NewReader(input), &buf); err == nil {
			t.Fatal("invalid password accepted")
		}
	}
	p := map[string]any{"username": "bob", "password_stdin": true}
	if err = registryInput(p, strings.NewReader("TEST_PRIVATE\n"), &buf); err != nil || p["password"] != "TEST_PRIVATE" || p["password_stdin"] != nil || strings.Contains(buf.String(), "TEST_PRIVATE") {
		t.Fatal("failed to read password privately", err)
	}
}
