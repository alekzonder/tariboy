package authkit

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"database/sql"
	"embed"
	"encoding/base64"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/doug-martin/goqu/v9"
	_ "github.com/doug-martin/goqu/v9/dialect/sqlite3"
	"github.com/google/uuid"
	"github.com/pressly/goose/v3"
	"golang.org/x/crypto/argon2"
	_ "modernc.org/sqlite"
)

//go:embed migrations/sqlite/*.sql
var migrations embed.FS

func migrate(db *sql.DB) error {
	files, err := fs.Sub(migrations, "migrations/sqlite")
	if err != nil {
		return err
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, db, files, goose.WithDisableGlobalRegistry(true))
	if err != nil {
		return err
	}
	ctx := context.Background()
	current, target, err := provider.GetVersions(ctx)
	if err != nil {
		return err
	}
	if current > target {
		return errors.New("auth database newer than binary")
	}
	_, err = provider.Up(ctx)
	return err
}

type Store struct {
	blockBuiltin bool
	dir          string
	db           *sql.DB
	q            *goqu.Database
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
	return &Store{dir: dir, db: db, q: goqu.New("sqlite3", db), o: o, now: time.Now, attempts: make(map[string]window)}, nil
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
	if err = migrate(s.db); err != nil {
		return "", err
	}
	token := secret("root_")
	if _, err = s.q.Insert("settings").Prepared(true).
		Rows(goqu.Record{"version": 1, "root": digest([]byte(token))}).Executor().Exec(); err != nil {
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
	// Only adopt a complete pre-Goose database. Never recreate missing credential tables.
	tables := []string{"users", "certs", "credentials"}
	n, err := s.q.From("sqlite_schema").Prepared(true).
		Where(goqu.Ex{"type": "table", "name": tables}).Count()
	if err != nil || n != int64(len(tables)) {
		s.Close()
		return nil, errors.New("invalid auth database")
	}
	if _, err = s.pair("ca"); err == nil {
		err = migrate(s.db)
	}
	if err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) scan(ds *goqu.SelectDataset, dest ...any) error {
	query, args, err := ds.Prepared(true).ToSQL()
	if err != nil {
		return err
	}
	return s.db.QueryRow(query, args...).Scan(dest...)
}

func (s *Store) rootHash() []byte {
	var hash []byte
	if s.scan(s.q.From("settings").Select("root").Where(goqu.Ex{"version": 1}), &hash) != nil {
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
	if _, err = s.q.Update("settings").Prepared(true).Set(goqu.Record{"root": digest([]byte(token))}).
		Where(goqu.Ex{"version": 1}).Executor().Exec(); err != nil {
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
	err := s.scan(s.q.From("users").Select("salt", "argon2id_v1").Where(goqu.Ex{"id": id}), &salt, &hash)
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
	idPrefix, secretPrefix := "tok_", "token_"
	if session {
		idPrefix, secretPrefix = "sess_", "session_"
	}
	id, token := idPrefix+uuid.NewString(), secret(secretPrefix)
	now := s.now()
	var expires any
	if ttl != 0 {
		expires = now.Add(ttl).UnixNano()
	}
	_, err := s.q.Insert("credentials").Prepared(true).Rows(goqu.Record{
		"id": id, "owner": owner, "name": name, "session": session, "hash": digest([]byte(token)),
		"created": now.UnixNano(), "touched": now.UnixNano(), "expires": expires,
	}).Executor().Exec()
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
	ds := s.q.From("users").Select("users.id", "login").
		Join(goqu.T("certs"), goqu.On(goqu.I("certs.owner").Eq(goqu.I("users.id")))).
		Where(goqu.Ex{"fingerprint": digest(cert.Raw), "revoked": nil}, goqu.C("expires").Gt(now.UnixNano()))
	if s.blockBuiltin {
		ds = ds.Where(goqu.Ex{"builtin": 0})
	}
	err := s.scan(ds, &p.ID, &p.User)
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
	ds := s.q.From("credentials").Select("id", "session").Where(
		goqu.Ex{"owner": p.ID, "revoked": nil},
		goqu.ExOr{"hash": hash, "id": id},
		goqu.Or(goqu.C("expires").IsNull(), goqu.C("expires").Gt(now.UnixNano())),
		goqu.Or(goqu.C("session").Eq(0), goqu.C("touched").Gt(cutoff)),
	)
	err = s.scan(ds, &p.credential, &p.session)
	if err != nil {
		return Principal{}, ErrDenied
	}
	p.cert = cert
	if touch {
		if _, err = s.q.Update("credentials").Prepared(true).Set(goqu.Record{"touched": now.UnixNano()}).
			Where(goqu.Ex{"id": p.credential}).Executor().Exec(); err != nil {
			return Principal{}, err
		}
	}
	return p, nil
}
