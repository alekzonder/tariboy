package authkit

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"golang.org/x/crypto/argon2"
	_ "modernc.org/sqlite"
)

const schema = `
CREATE TABLE settings(version INTEGER PRIMARY KEY CHECK(version=1), root BLOB NOT NULL);
CREATE TABLE users(id TEXT PRIMARY KEY, login TEXT UNIQUE NOT NULL, salt BLOB NOT NULL, argon2id_v1 BLOB NOT NULL);
CREATE TABLE certs(id TEXT PRIMARY KEY, owner TEXT REFERENCES users ON DELETE SET NULL, name TEXT NOT NULL, fingerprint BLOB UNIQUE NOT NULL, serial TEXT, issuer TEXT, created INTEGER, expires INTEGER, revoked INTEGER, builtin INTEGER);
CREATE UNIQUE INDEX active_names ON certs(owner,name) WHERE revoked IS NULL;
CREATE TABLE credentials(id TEXT PRIMARY KEY, owner TEXT NOT NULL REFERENCES users ON DELETE CASCADE, name TEXT NOT NULL, session INTEGER NOT NULL, hash BLOB UNIQUE NOT NULL, created INTEGER, touched INTEGER, expires INTEGER, revoked INTEGER);
`

type Store struct {
	blockBuiltin bool
	dir          string
	db           *sql.DB
	o            Options
	now          func() time.Time
	mu           sync.Mutex
	password     sync.Mutex
	attempts     map[string]window
}

type window struct {
	end   time.Time
	count int
}

func secret(prefix string) string {
	var b [32]byte
	rand.Read(b[:])
	return prefix + base64.RawURLEncoding.EncodeToString(b[:])
}

func digest(b []byte) []byte { h := sha256.Sum256(b); return h[:] }

func private(path string, dir bool) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.IsDir() != dir || (!dir && !info.Mode().IsRegular()) || info.Mode().Perm()&0077 != 0 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return errors.New("unsafe auth path")
	}
	return nil
}

func connect(dir string, o Options) (*Store, error) {
	path := filepath.Join(dir, "auth.db")
	if err := private(dir, true); err != nil {
		return nil, err
	}
	if err := private(path, false); err != nil {
		return nil, err
	}
	uri := url.URL{Scheme: "file", Path: path, RawQuery: "mode=rw&_pragma=foreign_keys(1)"}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return &Store{dir: dir, db: db, o: o, now: time.Now, attempts: make(map[string]window)}, nil
}

func Init(base string, o Options) (string, error) {
	dest := filepath.Join(base, "auth")
	if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
		return "", errors.New("auth already exists or inaccessible")
	}
	tmp, err := os.MkdirTemp(base, ".auth-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	if err = os.WriteFile(filepath.Join(tmp, "auth.db"), nil, 0600); err != nil {
		return "", err
	}
	s, err := connect(tmp, o)
	if err != nil {
		return "", err
	}
	defer s.Close()
	if _, err = s.db.Exec(schema); err != nil {
		return "", err
	}
	token := secret("root_")
	if _, err = s.db.Exec("INSERT INTO settings VALUES(1,?)", digest([]byte(token))); err != nil {
		return "", err
	}
	if _, err = s.rotate(); err != nil {
		return "", err
	}
	if o.ServerCert == "" {
		if _, err = s.renew(); err != nil {
			return "", err
		}
	}
	if _, err = s.TLS(); err != nil {
		return "", err
	}
	if err = s.Close(); err != nil {
		return "", err
	}
	if err = os.Rename(tmp, dest); err != nil {
		return "", err
	}
	return token, nil
}

func Open(base string, o Options) (*Store, error) {
	s, err := connect(filepath.Join(base, "auth"), o)
	if err != nil {
		return nil, err
	}
	var ok string
	if err = s.db.QueryRow("PRAGMA quick_check").Scan(&ok); err != nil || ok != "ok" || len(s.rootHash()) != 32 {
		s.Close()
		return nil, errors.New("invalid auth database")
	}
	if _, err = s.pair("ca"); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) rootHash() []byte {
	var hash []byte
	if s.db.QueryRow("SELECT root FROM settings WHERE version=1").Scan(&hash) != nil {
		return nil
	}
	return hash
}

func (s *Store) Root(token string) bool {
	return subtle.ConstantTimeCompare(s.rootHash(), digest([]byte(token))) == 1
}

func Reset(base string) (string, error) {
	s, err := Open(base, Options{})
	if err != nil {
		return "", err
	}
	defer s.Close()
	token := secret("root_")
	if _, err = s.db.Exec("UPDATE settings SET root=? WHERE version=1", digest([]byte(token))); err != nil {
		return "", err
	}
	return token, nil
}

func passwordHash(password string, salt []byte) []byte {
	return argon2.IDKey([]byte(password), salt, 2, 19*1024, 1, 32)
}

func (s *Store) verify(id, password string) error {
	now := s.now()
	w := s.attempts[id]
	if !now.Before(w.end) {
		w = window{end: now.Add(time.Minute)}
	}
	if w.count >= 10 {
		return ErrLimited
	}
	w.count++
	s.attempts[id] = w
	var salt, hash []byte
	err := s.db.QueryRow("SELECT salt,argon2id_v1 FROM users WHERE id=?", id).Scan(&salt, &hash)
	if err != nil || len(password) > 1024 || subtle.ConstantTimeCompare(passwordHash(password, salt), hash) != 1 {
		return ErrDenied
	}
	return nil
}

func (s *Store) Login(cert *x509.Certificate, user, password string) (string, error) {
	if !s.password.TryLock() {
		return "", ErrLimited
	}
	defer s.password.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.owner(cert)
	if err != nil {
		return "", ErrDenied
	}
	if err = s.verify(p.ID, password); err != nil {
		return "", err
	}
	if p.User != user {
		return "", ErrDenied
	}
	result, err := s.grant(p.ID, "", true, otherwise(s.o.Absolute, 30*24*time.Hour))
	return result["token"], err
}

func otherwise(d, fallback time.Duration) time.Duration {
	if d == 0 {
		return fallback
	}
	return d
}

func (s *Store) grant(owner, name string, session bool, ttl time.Duration) (map[string]string, error) {
	prefix := "token_"
	if session {
		prefix = "session_"
	}
	id, token := rand.Text(), secret(prefix)
	now := s.now()
	var expires any
	if ttl != 0 {
		expires = now.Add(ttl).UnixNano()
	}
	_, err := s.db.Exec("INSERT INTO credentials VALUES(?,?,?,?,?,?,?,?,NULL)", id, owner, name, session, digest([]byte(token)), now.UnixNano(), now.UnixNano(), expires)
	if err != nil {
		return nil, err
	}
	return map[string]string{"id": id, "token": token}, nil
}

func (s *Store) owner(cert *x509.Certificate) (Principal, error) {
	var p Principal
	if cert == nil {
		return p, ErrDenied
	}
	now := s.now()
	err := s.db.QueryRow("SELECT u.id,u.login FROM users u JOIN certs c ON c.owner=u.id WHERE fingerprint=? AND revoked IS NULL AND expires>? AND (builtin=0 OR NOT ?)", digest(cert.Raw), now.UnixNano(), s.blockBuiltin).Scan(&p.ID, &p.User)
	if err != nil || now.Before(cert.NotBefore) {
		return Principal{}, ErrDenied
	}
	return p, nil
}

func (s *Store) Check(cert *x509.Certificate, token string, touch bool) (Principal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.check(cert, digest([]byte(token)), "", touch)
}

func (s *Store) check(cert *x509.Certificate, hash []byte, id string, touch bool) (Principal, error) {
	p, err := s.owner(cert)
	if err != nil {
		return Principal{}, err
	}
	now := s.now()
	cutoff := now.Add(-otherwise(s.o.Idle, 7*24*time.Hour)).UnixNano()
	err = s.db.QueryRow(`SELECT id,session FROM credentials WHERE owner=? AND (hash=? OR id=?) AND revoked IS NULL
 AND (expires IS NULL OR expires>?) AND (session=0 OR touched>?)`, p.ID, hash, id, now.UnixNano(), cutoff).Scan(&p.credential, &p.session)
	if err != nil {
		return Principal{}, ErrDenied
	}
	p.cert = cert
	if touch {
		if _, err = s.db.Exec("UPDATE credentials SET touched=? WHERE id=?", now.UnixNano(), p.credential); err != nil {
			return Principal{}, err
		}
	}
	return p, nil
}
