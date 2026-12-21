package config

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/term"
)

func secretFile(dir, name, value string) error {
	if err := PrivateDir(dir); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".secret-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = io.WriteString(f, value+"\n")
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, name))
}

func SaveRoot(c Config, token string) error {
	return secretFile(filepath.Join(c.BaseDir, "auth"), "root.token", token)
}

func RootToken(c Config) (string, error) {
	if path := os.Getenv("TARIBOY_ROOT_TOKEN_FILE"); path != "" {
		return ReadToken(path)
	}
	path := filepath.Join(c.BaseDir, "auth", "root.token")
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		return ReadToken(path)
	}
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return "", errors.New("set TARIBOY_ROOT_TOKEN_FILE to a private root token file")
	}
	fmt.Fprint(os.Stderr, "Root token: ")
	b, err := term.ReadPassword(fd)
	fmt.Fprintln(os.Stderr)
	if err != nil || len(b) == 0 {
		return "", errors.New("root token required")
	}
	return string(b), nil
}

func NewProof(c Config) ([]byte, error) {
	key := rand.Text()
	return []byte(key), secretFile(c.RuntimeDir, "admin.key", key)
}

// Bind the proof to both the daemon instance key and the TCP connection.
// A process occupying a stale admin port cannot forward this challenge.
func signature(key []byte, challenge, addr string) string {
	mac := hmac.New(sha256.New, key)
	io.WriteString(mac, challenge+"\n"+addr)
	return hex.EncodeToString(mac.Sum(nil))
}

func AdminProof(key []byte) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		challenge := r.Header.Get("X-Tariboy-Challenge")
		if r.Method != "GET" || len(challenge) < 16 || len(challenge) > 128 || len(r.Header.Values("Origin")) != 0 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Tariboy-Proof", signature(key, challenge, r.RemoteAddr))
		w.WriteHeader(http.StatusNoContent)
	})
}

func AdminClient(c Config) (*http.Client, error) {
	addr, err := net.ResolveTCPAddr("tcp4", c.AdminListen)
	if err != nil || addr.IP.String() != "127.0.0.1" || addr.String() != c.AdminListen {
		return nil, errors.New("invalid local admin address")
	}
	if err = PrivateDir(c.RuntimeDir); err != nil {
		return nil, err
	}
	key, err := ReadToken(filepath.Join(c.RuntimeDir, "admin.key"))
	if err != nil {
		return nil, err
	}
	tr := &http.Transport{ResponseHeaderTimeout: 30 * time.Second}
	tr.DialContext = func(ctx context.Context, network, target string) (net.Conn, error) {
		if target != c.AdminListen {
			return nil, errors.New("unexpected admin endpoint")
		}
		conn, err := (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, network, target)
		if err != nil {
			return nil, err
		}
		if err = verifyPeer(conn, []byte(key)); err != nil {
			conn.Close()
			return nil, err
		}
		return conn, nil
	}
	return &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, nil
}

func verifyPeer(conn net.Conn, key []byte) error {
	if err := conn.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
		return err
	}
	nonce := rand.Text()
	req, err := http.NewRequest(http.MethodGet, "http://"+conn.RemoteAddr().String()+"/proof", nil)
	if err != nil {
		return err
	}
	req.Header.Set("X-Tariboy-Challenge", nonce)
	if err = req.Write(conn); err != nil {
		return err
	}
	res, err := http.ReadResponse(bufio.NewReader(io.LimitReader(conn, 4096)), req)
	if err != nil {
		return errors.New("invalid local daemon challenge response")
	}
	defer res.Body.Close()
	want := signature(key, nonce, conn.LocalAddr().String())
	if res.StatusCode != 204 || !hmac.Equal([]byte(want), []byte(res.Header.Get("X-Tariboy-Proof"))) {
		return errors.New("local daemon proof failed")
	}
	return conn.SetDeadline(time.Time{})
}

var clientKeys = []string{"TARIBOY_CONTEXT", "TARIBOY_TOKEN", "TARIBOY_URL", "TARIBOY_RPC_URL", "TARIBOY_CA_CERT", "TARIBOY_CLIENT_CERT", "TARIBOY_CLIENT_KEY", "TARIBOY_ROOT_TOKEN_FILE"}

func ScrubEnv() {
	for _, key := range clientKeys {
		os.Unsetenv(key)
	}
}

func ChildEnv() []string {
	var out []string
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if !slices.Contains(clientKeys, key) {
			out = append(out, entry)
		}
	}
	return out
}
