package commands

import (
	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/registry"
)

// RegistryHandlers supplies local CLI handlers for image transfers and Compose.
// Omitted handlers reserve the commands for help only.
type RegistryHandlers struct {
	Push    dispatch.HandlerFunc
	Pull    dispatch.HandlerFunc
	Login   dispatch.HandlerFunc
	Compose func(verb string) dispatch.HandlerFunc
}

func registryCLIOnly(*dispatch.Ctx, registry.Request) (any, error) {
	return nil, api.UserError{Code: "cli_only", Msg: "registry commands run only in the tariboy CLI"}
}

func pushCmd(handler dispatch.HandlerFunc) dispatch.Command {
	return dispatch.Command{
		Path:    "push",
		Summary: "Push a local image to a tariboy-store registry",
		Args: []registry.Arg{
			{Name: "ref", Type: registry.String, Required: true, Help: "image ref name:tag"},
			{Name: "registry", Flag: "registry", Type: registry.String, Required: true, Help: "store base URL, e.g. https://host:8443"},
		},
		Handler: handler,
	}
}

func pullCmd(handler dispatch.HandlerFunc) dispatch.Command {
	return dispatch.Command{
		Path:    "pull",
		Summary: "Pull an image from a tariboy-store registry into the local image store",
		Args: []registry.Arg{
			{Name: "ref", Type: registry.String, Required: true, Help: "image ref name:tag"},
			{Name: "registry", Flag: "registry", Type: registry.String, Required: true, Help: "store base URL, e.g. https://host:8443"},
		},
		Handler: handler,
	}
}

func loginCmd(handler dispatch.HandlerFunc) dispatch.Command {
	return dispatch.Command{
		Path:    "login",
		Summary: "Store a bearer token for a tariboy-store registry",
		Help:    "Reads the token from --token-file, or from stdin if omitted. The token is NEVER taken from argv, to keep it out of ps output and shell history.",
		Args: []registry.Arg{
			{Name: "registry", Type: registry.String, Required: true, Help: "store base URL, e.g. https://host:8443"},
			{Name: "token-file", Flag: "token-file", Type: registry.String, Help: "file holding the bearer token (stdin if omitted)"},
			{Name: "ca", Flag: "ca", Type: registry.String, Help: "path to a CA/cert PEM to trust for this registry"},
		},
		Handler: handler,
	}
}
