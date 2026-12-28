package api

import (
	"context"
	"errors"

	"github.com/alekzonder/tariboy/next/core"
)

type registryLogin struct {
	Host     string `json:"host"`
	Username string `json:"username"`
	Password string `json:"password"`
}
type registryHost struct {
	Host string `json:"host"`
}

func registries(a *API, r *core.Runtime) error {
	return errors.Join(
		bind(a, "core.registry.login", "Save credentials for an HTTPS registry", "host", "", func(ctx context.Context, p registryLogin) (registryHost, error) {
			return registryHost{p.Host}, r.Images.RegistryLogin(ctx, p.Host, p.Username, p.Password)
		}),
		bind(a, "core.registry.logout", "Forget credentials for one registry", "host", "", func(_ context.Context, p registryHost) (registryHost, error) {
			return registryHost{p.Host}, r.Images.RegistryLogout(p.Host)
		}))
}
