package daemon

import (
	"strings"

	"github.com/alekzonder/tariboy/internal/core/store"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

const customerLoginKey = "customer_login"

// The configured login applies to new work for this daemon lifetime.
func resolveCustomerLogin(st *store.Store) (string, error) {
	if value, ok, err := st.ConfigGet(customerLoginKey); err != nil {
		return "", err
	} else if login := strings.TrimSpace(value); ok && login != "" {
		return login, nil
	}
	login := modproto.DefaultCustomerLogin
	return login, st.ConfigSet(customerLoginKey, login)
}

func operatorLogin(customer string) (login, principal string) {
	login = strings.TrimPrefix(strings.TrimSpace(customer), "user:")
	return login, "user:" + login
}
