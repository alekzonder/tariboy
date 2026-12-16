package cli

import (
	"errors"
	"io"
	"os"
	"strings"

	"github.com/alekzonder/tariboy/internal/apierror"
	"github.com/alekzonder/tariboy/internal/core/client"
	"github.com/alekzonder/tariboy/internal/core/registry"
	"github.com/alekzonder/tariboy/internal/operatorproto"
)

func secretSet(c *Ctx, p registry.Request) (any, error) {
	value, err := resolveSecretValue(p.String("value"), os.Stdin)
	if err != nil {
		return nil, apierror.UserError{Code: "no_value", Msg: err.Error()}
	}
	cl := client.New(c.Socket)
	route := "/api/agents/" + p.String("name") + "/secrets"
	if _, err := cl.Call("POST", route, map[string]string{
		"name": p.String("name"), "key": p.String("key"), "value": value,
	}); err != nil {
		return nil, err
	}
	return operatorproto.SecretStored{Name: p.String("name"), Key: p.String("key"), Stored: true}, nil
}

func resolveSecretValue(flagVal string, stdin io.Reader) (string, error) {
	if flagVal != "" {
		return flagVal, nil
	}
	data, err := io.ReadAll(stdin)
	if err != nil {
		return "", err
	}
	v := strings.TrimRight(string(data), "\n")
	if v == "" {
		return "", errors.New("no value given (pass --value or pipe on stdin)")
	}
	return v, nil
}
