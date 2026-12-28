package core

import "context"

// RegistryLogin verifies and saves credentials for subsequent image transfers.
func (s *Images) RegistryLogin(ctx context.Context, host, username, password string) error {
	return s.store.Login(ctx, host, username, password)
}

// RegistryLogout removes a saved login without touching local images.
func (s *Images) RegistryLogout(host string) error {
	return s.store.Logout(host)
}
