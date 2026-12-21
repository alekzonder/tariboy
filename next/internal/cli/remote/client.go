package remote

import (
	"bytes"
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
	"github.com/alekzonder/tariboy/next/libs/authkit"
	dk "github.com/alekzonder/tariboy/next/libs/diagnostickit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

// Client shares transport and credentials with the terminal upgrade.
func Client(c config.Config) (*rpckit.HTTPClient, error) {
	switch c.Context {
	case "root":
		client, err := config.AdminClient(c)
		if err != nil {
			return nil, err
		}
		token, err := config.RootToken(c)
		if err != nil {
			return nil, err
		}
		return &rpckit.HTTPClient{URL: "http://" + c.AdminListen + "/rpc", Client: client, Header: bearer(token)}, nil
	case "", "local":
		if c.Mode == "secure" {
			return nil, dk.New("context_required", "Choose a named context or --context root for secure mode")
		}
	default:
		p, err := userProfile(c.Context)
		if err != nil {
			return nil, err
		}
		return p.client(false)
	}
	endpoint := os.Getenv("TARIBOY_RPC_URL")
	cl := &rpckit.HTTPClient{URL: "http://local/rpc", Client: rpckit.UnixClient(c.Socket())}
	if endpoint != "" {
		u, err := url.Parse(endpoint)
		if err != nil || u.Scheme != "http" || !net.ParseIP(u.Hostname()).IsLoopback() || u.Port() == "" || endpoint != "http://"+u.Host+"/rpc" {
			return nil, errors.New("TARIBOY_RPC_URL must be http://LOOPBACK-IP:PORT/rpc")
		}
		if c.Mode == "local" {
			if u.Host != c.Listen {
				return nil, errors.New("unexpected local endpoint")
			}
		} else {
			token, err := config.ReadToken(c.TokenFile)
			if err != nil {
				return nil, err
			}
			cl.Header = bearer(token)
		}
		cl.URL = endpoint
		cl.Client = &http.Client{Transport: &http.Transport{ResponseHeaderTimeout: 30 * time.Second}}
	}
	cl.Client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return cl, nil
}

func Subscribe(ctx context.Context, p *rpckit.Peer, id, method string, params any) error {
	var ok bool
	err := p.Call(ctx, "daemon.watch", map[string]any{"method": method, "params": params, "id": id}, &ok)
	if err == nil && !ok {
		return errors.New("watch rejected")
	}
	return err
}

func watch(ctx context.Context, c *rpckit.HTTPClient, method string, params any, receive func(json.RawMessage) error) error {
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
	if err := Subscribe(ctx, peer, "cli", method, params); err != nil {
		return err
	}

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
			if err := receive(msg.Result); err != nil {
				return err
			}
		}
	}
}

func bearer(token string) http.Header {
	return http.Header{"Authorization": {"Bearer " + token}}
}

func userProfile(name string) (profile, error) {
	var p profile
	var err error
	if name == "@direct" {
		p, err = fromFiles(os.Getenv("TARIBOY_URL"), os.Getenv("TARIBOY_CLIENT_CERT"), os.Getenv("TARIBOY_CLIENT_KEY"), os.Getenv("TARIBOY_CA_CERT"))
	} else {
		p, err = load(name)
	}
	if err != nil {
		return p, dk.New("context_invalid", "Check the context name and private credential files").WithCause(err)
	}
	if token := os.Getenv("TARIBOY_TOKEN"); token != "" {
		p.Session = token
	}
	return p, nil
}

func (p profile) client(login bool) (*rpckit.HTTPClient, error) {
	conf, err := p.tlsConfig()
	if err != nil {
		return nil, dk.New("context_invalid", "Check the HTTPS origin, certificate, key and CA").WithCause(err)
	}
	cl := &rpckit.HTTPClient{URL: p.URL + "/rpc", Client: &http.Client{
		Transport:     &http.Transport{TLSClientConfig: conf, ResponseHeaderTimeout: 30 * time.Second, TLSHandshakeTimeout: 10 * time.Second},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	if !login {
		if p.Session == "" {
			return nil, dk.New("login_required", "Run tariboy login or set TARIBOY_TOKEN")
		}
		cl.Header = bearer(p.Session)
	}
	return cl, nil
}

func Auth(ctx context.Context, c config.Config, r authkit.Request) (json.RawMessage, error) {
	switch r.Action {
	case "login", "logout", "password.change":
		if !named(c.Context) || os.Getenv("TARIBOY_TOKEN") != "" {
			return nil, dk.New("context_required", "Select a named profile without TARIBOY_TOKEN")
		}
		return session(ctx, c.Context, r)
	}
	if c.Context == "local" || c.Context == "" {
		return nil, dk.New("context_required", "Choose a secure context")
	}
	cl, err := Client(c)
	if err != nil {
		return nil, err
	}
	return post(ctx, cl, r)
}

func session(ctx context.Context, name string, r authkit.Request) (json.RawMessage, error) {
	lock, err := lockProfiles()
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	p, err := load(name)
	if err != nil {
		return nil, err
	}
	cl, err := p.client(r.Action == "login")
	if err != nil {
		return nil, err
	}
	data, err := post(ctx, cl, r)
	if err != nil && r.Action != "logout" {
		return nil, err
	}
	p.Session = ""
	if r.Action == "login" {
		var result struct{ Token string }
		if json.Unmarshal(data, &result) != nil || result.Token == "" {
			return nil, errors.New("invalid login result")
		}
		p.Session = result.Token
	}
	if e := p.save(lock.Name(), name); e != nil {
		return nil, dk.New("session_save_failed", "Could not update the local session. Check and revoke sessions on the server.").WithCause(e)
	}
	if err != nil {
		return nil, dk.New("logout_unconfirmed", "Local session removed. Server revocation unconfirmed.").WithCause(err)
	}
	return json.RawMessage(`{"ok":true}`), nil
}

func post(ctx context.Context, cl *rpckit.HTTPClient, r authkit.Request) (json.RawMessage, error) {
	defer cl.Client.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	path := "/auth"
	if r.Action == "login" {
		path = "/login"
	}
	b, err := json.Marshal(r)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(cl.URL, "/rpc")+path, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	if cl.Header != nil {
		req.Header = cl.Header.Clone()
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := cl.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, dk.New("auth_failed", "Access request failed with HTTP "+http.StatusText(res.StatusCode))
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil || !json.Valid(data) {
		return nil, errors.New("invalid auth response")
	}
	return data, nil
}
