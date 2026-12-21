// Package authkit manages operator credentials and client certificate registration.
package authkit

import (
	"crypto/x509"
	"errors"
	"time"
)

var (
	ErrDenied  = errors.New("access denied")
	ErrLimited = errors.New("too many attempts")
)

type Options struct {
	ServerNames string        `json:"server_names,omitzero" yaml:"server_names"`
	ServerCert  string        `json:"server_cert,omitzero" yaml:"server_cert"`
	ServerKey   string        `json:"server_key,omitzero" yaml:"server_key"`
	ClientCA    string        `json:"client_ca,omitzero" yaml:"client_ca"`
	Idle        time.Duration `json:"idle,omitzero" yaml:"idle"`
	Absolute    time.Duration `json:"absolute,omitzero" yaml:"absolute"`
	CALife      time.Duration `json:"ca_life,omitzero" yaml:"ca_life"`
	ServerLife  time.Duration `json:"server_life,omitzero" yaml:"server_life"`
	ClientLife  time.Duration `json:"client_life,omitzero" yaml:"client_life"`
}

type Principal struct {
	ID, User   string
	Root       bool
	credential string
	cert       *x509.Certificate
	session    bool
}

type Request struct {
	Action   string `json:"action,omitempty"`
	User     string `json:"user,omitempty"`
	Password string `json:"password,omitempty"`
	Current  string `json:"current,omitempty"`
	Name     string `json:"name,omitempty"`
	ID       string `json:"id,omitempty"`
	PEM      string `json:"pem,omitempty"`
	TTL      string `json:"ttl,omitempty"`
}
