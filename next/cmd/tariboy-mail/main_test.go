package main

import (
	"context"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/libs/mailkit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func TestInbox(t *testing.T) {
	if os.Getenv("TMAIL_TEST_COMMAND") == "1" {
		os.Args = []string{"tariboy-mail", "--json", "inbox"}
		main()
		return
	}
	dir, err := os.MkdirTemp("/tmp", "mail-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	l, err := net.Listen("unix", dir+"/tools.sock")
	if err != nil {
		t.Fatal(err)
	}
	var rpc rpckit.Registry
	if err := rpckit.Register(&rpc, "core.mail.list", func(context.Context, mailkit.ListParams) ([]mailkit.Letter, error) {
		return []mailkit.Letter{}, nil
	}); err != nil {
		t.Fatal(err)
	}
	s := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" || r.URL.Path != "/rpc" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		rpc.ServeHTTP(w, r)
	})}
	defer s.Close()
	go s.Serve(l)
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestInbox$")
	cmd.Env = append(os.Environ(), "TMAIL_TEST_COMMAND=1", "TARIBOY_TOOLS_SOCKET="+l.Addr().String(), "TARIBOY_TOOLS_TOKEN=test-token")
	if out, err := cmd.CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != "[]" {
		t.Fatalf("%q, %v", out, err)
	}
}
