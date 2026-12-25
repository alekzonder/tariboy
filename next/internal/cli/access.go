package cli

import (
	"bufio"
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/alekzonder/tariboy/next/internal/cli/output"
	"github.com/alekzonder/tariboy/next/internal/cli/remote"
	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/alekzonder/tariboy/next/libs/authkit"
	dk "github.com/alekzonder/tariboy/next/libs/diagnostickit"
	"golang.org/x/term"
)

func (o options) access(ctx context.Context, path string, p map[string]any, in io.Reader, out, diagnostics io.Writer) error {
	encode := output.New(out, o.machine, false, nil).Encode
	if strings.HasPrefix(path, "context.") {
		result, err := remote.ContextCommand(path, o.target, p)
		if err != nil {
			return dk.New("context_invalid", "Check the context name, HTTPS origin and private credential files").WithCause(err)
		}
		return encode(result)
	}
	if path == "cert.csr" {
		return csr(p["out"].(string), encode)
	}
	offline := strings.HasPrefix(path, "auth.")
	c, err := o.loadConfig(offline)
	if err != nil {
		return err
	}
	if offline {
		return offlineAuth(c, path, p["save_root_token"] == true, encode, diagnostics)
	}
	if path == "ca.rotate" && p["confirm"] != true {
		return dk.New("confirmation_required", "Confirm CA replacement with --confirm")
	}
	s := func(key string) string { v, _ := p[key].(string); return v }
	r := authkit.Request{Action: path, Name: s("name"), User: s("user"), ID: s("id"), TTL: s("ttl")}
	if path == "login" || path == "password.change" {
		ctx, err = remote.PinSession(ctx, c)
		if err != nil {
			return err
		}
	}
	if err = readInputs(&r, in, diagnostics, cmp.Or(s("csr"), s("cert"))); err != nil {
		return err
	}
	if path == "cert.issue" || path == "cert.sign" {
		return issue(ctx, c, r, s("out"), encode)
	}
	data, err := remote.Auth(ctx, c, r)
	if err != nil {
		return err
	}
	if path == "ca.show" && !o.machine {
		var result struct{ CA string }
		if err = json.Unmarshal(data, &result); err != nil {
			return err
		}
		_, err = io.WriteString(out, result.CA)
		return err
	}
	return encode(data)
}

func offlineAuth(c config.Config, path string, save bool, encode func(any) error, diagnostics io.Writer) error {
	if c.Mode != "secure" {
		return dk.New("config_invalid", "Set secure access mode before initializing authentication")
	}
	lock, err := config.LockBase(c.BaseDir)
	if err != nil {
		return dk.New("auth_locked", "Stop the daemon and verify the base format before changing authentication").WithCause(err)
	}
	defer lock.Close()
	var token string
	if path == "auth.init" {
		token, err = authkit.Init(c.BaseDir, c.Auth)
	} else {
		token, err = authkit.Reset(c.BaseDir)
	}
	if err != nil {
		return dk.New("auth_failed", "Check secure settings and authentication storage").WithCause(err)
	}
	if path != "auth.init" {
		fmt.Fprintln(diagnostics, "Discard all old copies of the root token.")
		if !save {
			if e := os.Remove(filepath.Join(c.BaseDir, "auth", "root.token")); e != nil && !errors.Is(e, os.ErrNotExist) {
				fmt.Fprintln(diagnostics, "Remove stale auth/root.token manually.")
			}
		}
	}
	if save {
		err = config.SaveRoot(c, token)
		if err == nil {
			return encode(map[string]bool{"saved": true})
		}
	} else {
		err = encode(map[string]string{"token": token})
	}
	if err != nil {
		return dk.New("auth_delivery_failed", "Token changed but delivery failed. Run tariboy auth root-token reset.").WithCause(err)
	}
	return nil
}

func readInputs(r *authkit.Request, in io.Reader, diagnostics io.Writer, file string) error {
	if r.Action == "cert.sign" || r.Action == "cert.import" {
		f, err := os.Open(file)
		if err != nil {
			return err
		}
		defer f.Close()
		data, err := io.ReadAll(io.LimitReader(f, 120<<10+1))
		if err != nil || len(data) > 120<<10 {
			return dk.New("invalid_pem", "Expected a readable PEM file up to 120 KiB")
		}
		r.PEM = string(data)
		return nil
	}
	switch r.Action {
	case "login", "user.create", "user.reset-password", "password.change":
	default:
		return nil
	}
	if in == nil {
		return errors.New("password required")
	}
	scanner := bufio.NewScanner(io.LimitReader(in, 8192))
	prompt := func(label string) (string, error) {
		if f, ok := in.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
			fmt.Fprint(diagnostics, label, ": ")
			b, err := term.ReadPassword(int(f.Fd()))
			fmt.Fprintln(diagnostics)
			return string(b), err
		}
		if !scanner.Scan() {
			return "", dk.New("missing_input", "Supply login and password inputs one per line")
		}
		return scanner.Text(), nil
	}
	var err error
	if r.Action == "login" && r.User == "" {
		r.User, err = prompt("User")
	}
	if r.Action == "password.change" {
		r.Current, err = prompt("Current password")
	}
	if err != nil {
		return err
	}
	r.Password, err = prompt("Password")
	return err
}

func csr(dir string, encode func(any) error) error {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{}, key)
	if err != nil {
		return err
	}
	private, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}
	if err = os.Mkdir(dir, 0700); err != nil {
		return err
	}
	files := map[string]string{
		"client.csr": string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der})),
		"client.key": string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: private})),
	}
	if err = saveFiles(dir, files); err != nil {
		return err
	}
	return encode(dir)
}

func issue(ctx context.Context, c config.Config, r authkit.Request, dir string, encode func(any) error) error {
	if err := os.Mkdir(dir, 0700); err != nil {
		return dk.New("output_invalid", "Choose an unused directory for --out").WithCause(err)
	}
	data, err := remote.Auth(ctx, c, r)
	if err != nil {
		os.Remove(dir)
		return err
	}
	var result struct{ Cert, Key, CA, ID string }
	if err = json.Unmarshal(data, &result); err != nil {
		return err
	}
	files := map[string]string{"client.pem": result.Cert, "ca.pem": result.CA}
	if r.Action == "cert.issue" {
		files["client.key"] = result.Key
	}
	if err = saveFiles(dir, files); err != nil {
		return dk.New("delivery_failed", "Certificate issued but delivery failed. Check cert list and revoke the unused certificate.").WithCause(err)
	}
	return encode(map[string]string{"directory": dir, "id": result.ID})
}

func saveFiles(dir string, files map[string]string) error {
	for name, data := range files {
		if data == "" {
			return errors.New("missing certificate data")
		}
		f, err := os.OpenFile(filepath.Join(dir, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		_, err = io.WriteString(f, data)
		if err = errors.Join(err, f.Close()); err != nil {
			return err
		}
	}
	return nil
}
