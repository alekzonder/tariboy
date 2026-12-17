package shim

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"

	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

// tool uses the current iteration's private endpoint for both discovery and calls.
func tool(args []string, out io.Writer) error {
	if len(args) < 1 || len(args) > 2 || args[0] == "list" && len(args) != 1 {
		return errors.New("usage: ttool list | ttool MODULE.TOOL [JSON]")
	}
	socket, token := os.Getenv("TARIBOY_TOOLS_SOCKET"), os.Getenv("TARIBOY_TOOLS_TOKEN")
	if socket == "" || token == "" {
		return errors.New("no active iteration")
	}
	client := rpckit.HTTPClient{URL: "http://local/", Client: rpckit.UnixClient(socket), Header: http.Header{"Authorization": {"Bearer " + token}}}
	defer client.Client.CloseIdleConnections()
	method := "core.tool.list"
	var input any = struct{}{}
	if args[0] != "list" {
		method = "core.tool.call"
		params := json.RawMessage("{}")
		if len(args) == 2 {
			params = json.RawMessage(args[1])
		}
		input = struct {
			Name   string          `json:"name"`
			Params json.RawMessage `json:"params"`
		}{args[0], params}
	}
	var result json.RawMessage
	if err := client.Call(context.Background(), method, input, &result); err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(result)
}
