package remote

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

// Client shares transport and credentials with the terminal upgrade.
func Client(c config.Config) (*rpckit.HTTPClient, error) {
	endpoint := os.Getenv("TARIBOY_RPC_URL")
	cl := &rpckit.HTTPClient{URL: "http://local/rpc", Client: rpckit.UnixClient(c.Socket())}
	if endpoint != "" {
		u, err := url.Parse(endpoint)
		if err != nil || u.Scheme != "http" || !net.ParseIP(u.Hostname()).IsLoopback() || u.Port() == "" || endpoint != "http://"+u.Host+"/rpc" {
			return nil, errors.New("TARIBOY_RPC_URL must be http://LOOPBACK-IP:PORT/rpc")
		}
		token, err := config.ReadToken(c.TokenFile)
		if err != nil {
			return nil, err
		}
		cl.URL = endpoint
		cl.Header = http.Header{"Authorization": {"Bearer " + token}}
		cl.Client = &http.Client{Transport: &http.Transport{ResponseHeaderTimeout: 30 * time.Second}}
	}
	cl.Client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return cl, nil
}

func watch(ctx context.Context, c *rpckit.HTTPClient, method string, params any, out io.Writer) error {
	peer, err := rpckit.Dial(ctx, "ws"+strings.TrimPrefix(c.URL, "http"), c.Client, c.Header, nil)
	if err != nil {
		return err
	}
	defer peer.Close()
	updates, stop, err := peer.Subscribe("daemon.changed")
	if err != nil {
		return err
	}
	defer stop()
	var ok bool
	if err := peer.Call(ctx, "daemon.watch", map[string]any{"method": method, "params": params, "id": "cli"}, &ok); err != nil {
		return err
	}
	if !ok {
		return errors.New("watch rejected")
	}
	enc := json.NewEncoder(out)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-peer.Done():
			return errors.New("watch disconnected, run again to refresh")
		case b := <-updates:
			var msg struct {
				ID     string
				Result json.RawMessage
			}
			if json.Unmarshal(b, &msg) != nil || msg.ID != "cli" || len(msg.Result) == 0 {
				return errors.New("invalid watch update")
			}
			if err := enc.Encode(msg.Result); err != nil {
				return err
			}
		}
	}
}
