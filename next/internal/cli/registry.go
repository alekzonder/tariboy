package cli

import (
	"errors"
	"io"
	"os"

	"github.com/alekzonder/tariboy/next/libs/authkit"
	"golang.org/x/term"
)

func registryInput(p map[string]any, in io.Reader, diagnostics io.Writer) error {
	user, _ := p["username"].(string)
	f, ok := in.(*os.File)
	interactive := ok && term.IsTerminal(int(f.Fd()))
	if !interactive && p["password_stdin"] != true {
		return errors.New("use --username and --password-stdin for non-interactive login")
	}
	if p["password_stdin"] == true {
		if user == "" {
			return errors.New("--password-stdin requires --username")
		}
		if interactive {
			return errors.New("pipe a password to --password-stdin")
		}
	}
	delete(p, "password_stdin")
	r := authkit.Request{Action: "login", User: user}
	if err := readInputs(&r, in, diagnostics, ""); err != nil {
		return err
	}
	if r.User == "" || r.Password == "" || len(r.User)+len(r.Password) > 8192 {
		return errors.New("invalid registry login input")
	}
	p["username"], p["password"] = r.User, r.Password
	return nil
}
