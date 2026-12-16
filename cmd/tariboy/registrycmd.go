package main

import (
	"io"
	"os"
	"strings"

	"github.com/alekzonder/tariboy/internal/apierror"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/registry"
	"github.com/alekzonder/tariboy/internal/imageref"
	"github.com/alekzonder/tariboy/internal/paths"
	"github.com/alekzonder/tariboy/internal/regclient"
)

func imagesDirFor(c *dispatch.Ctx) string {
	return paths.Paths{Base: c.BaseDir}.ImagesDir()
}

// clientFor loads per-registry credentials and builds a TLS-trusting client.
func clientFor(c *dispatch.Ctx, regURL string) (*regclient.Client, error) {
	rs, err := regclient.LoadRegistries(c.BaseDir)
	if err != nil {
		return nil, err
	}
	reg, ok := rs.Get(regURL)
	if !ok {
		return nil, apierror.UserError{Code: "not_logged_in", Msg: "no credentials for " + regURL + " (run: tariboy login " + regURL + ")"}
	}
	cl, err := regclient.NewClient(regURL, reg.Token, reg.CA)
	if err != nil {
		return nil, apierror.UserError{Code: "bad_registry", Msg: err.Error()}
	}
	return cl, nil
}

func registryTransferTarget(c *dispatch.Ctx, p registry.Request) (imageref.Ref, *regclient.Client, error) {
	ref, err := imageref.ParseRef(p.String("ref"))
	if err != nil {
		return imageref.Ref{}, nil, apierror.UserError{Code: "bad_ref", Msg: err.Error()}
	}
	cl, err := clientFor(c, p.String("registry"))
	return ref, cl, err
}

func registryPush(c *dispatch.Ctx, p registry.Request) (any, error) {
	ref, cl, err := registryTransferTarget(c, p)
	if err != nil {
		return nil, err
	}
	res, err := regclient.Push(p.Ctx, imagesDirFor(c), ref, cl)
	if err != nil {
		return nil, apierror.UserError{Code: "push_failed", Msg: err.Error()}
	}
	return res, nil
}

func registryPull(c *dispatch.Ctx, p registry.Request) (any, error) {
	ref, cl, err := registryTransferTarget(c, p)
	if err != nil {
		return nil, err
	}
	res, err := regclient.Pull(p.Ctx, imagesDirFor(c), ref, cl)
	if err != nil {
		return nil, apierror.UserError{Code: "pull_failed", Msg: err.Error()}
	}
	return res, nil
}

func registryLogin(c *dispatch.Ctx, p registry.Request) (any, error) {
	regURL := p.String("registry")
	tokenFile := p.String("token-file")
	var tok string
	if tokenFile != "" {
		b, err := os.ReadFile(tokenFile)
		if err != nil {
			return nil, apierror.UserError{Code: "bad_token_file", Msg: err.Error()}
		}
		tok = strings.TrimSpace(string(b))
	} else {
		b, err := io.ReadAll(os.Stdin)
		if err != nil {
			return nil, apierror.UserError{Code: "bad_stdin", Msg: err.Error()}
		}
		tok = strings.TrimSpace(string(b))
	}
	if tok == "" {
		return nil, apierror.UserError{Code: "empty_token", Msg: "no token provided (use --token-file or pipe it on stdin)"}
	}
	ca := p.String("ca")
	rs, err := regclient.LoadRegistries(c.BaseDir)
	if err != nil {
		return nil, err
	}
	rs.Set(regURL, regclient.Registry{Token: tok, CA: ca})
	if err := rs.Save(); err != nil {
		return nil, err
	}
	return registryLoginResult{LoggedIn: true, Registry: regURL}, nil
}

// registryLoginResult confirms the registry a token was saved for. The fields keep
// the key order of the former map result.
type registryLoginResult struct {
	LoggedIn bool   `json:"logged_in"`
	Registry string `json:"registry"`
}
