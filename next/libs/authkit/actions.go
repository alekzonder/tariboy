package authkit

import (
	"crypto/rand"
	"database/sql"
	"errors"
	"strings"
	"time"
	"unicode"

	"github.com/doug-martin/goqu/v9"
	"github.com/google/uuid"
)

func validName(s string) bool {
	return len(s) > 0 && len(s) <= 256 && s == strings.TrimSpace(s) && strings.IndexFunc(s, unicode.IsControl) < 0
}

func (s *Store) Do(p Principal, r Request) (any, error) {
	if r.Action == "password.change" || r.Action == "user.reset-password" || r.Action == "user.create" {
		if !s.password.TryLock() {
			return nil, ErrLimited
		}
		defer s.password.Unlock()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if p.Root {
		switch r.Action {
		case "ca.show":
			ca, err := s.pair("ca")
			if err != nil {
				return nil, err
			}
			return map[string]string{"ca": encode("CERTIFICATE", ca.Leaf.Raw)}, nil
		case "ca.rotate":
			return s.rotate()
		case "server.renew":
			return s.renew()
		case "user.list":
			return list(s.q.From("users").Select("id", goqu.C("login").As("user")).Order(goqu.C("login").Asc()))
		case "user.create":
			return s.passwordUpdate("", r)
		}
		p.ID = ""
		if r.User != "" {
			if err := s.scan(s.q.From("users").Select("id").Where(goqu.Ex{"login": r.User}), &p.ID); err != nil {
				return nil, ErrDenied
			}
		}
	} else {
		// A revocation may have committed between the transport check and the action.
		var err error
		p, err = s.check(p.cert, nil, p.credential, false)
		if err != nil || r.User != "" && r.User != p.User {
			return nil, ErrDenied
		}
	}
	if p.Root && p.ID != "" {
		switch r.Action {
		case "user.delete":
			result, err := change(s.q.Delete("users").Prepared(true).Where(goqu.Ex{"id": p.ID}).Executor().Exec())
			if err == nil {
				delete(s.attempts, p.ID)
				result["id"] = p.ID
			}
			return result, err
		case "user.reset-password":
			return s.passwordUpdate(p.ID, r)
		case "cert.issue", "cert.sign", "cert.import":
			if !validName(r.Name) {
				return nil, errors.New("invalid device name")
			}
			return s.issue(p.ID, r)
		}
	}
	return s.selfService(p, r)
}

func (s *Store) selfService(p Principal, r Request) (any, error) {
	owner := p.ID
	scope := goqu.Ex{}
	if owner != "" {
		scope["owner"] = owner
	}

	switch r.Action {
	case "password.change":
		if !p.session {
			return nil, ErrDenied
		}
		if err := s.verify(owner, r.Current); err != nil {
			return nil, err
		}
		return s.passwordUpdate(owner, r)
	case "logout":
		if !p.session {
			return nil, ErrDenied
		}
		r.ID = p.credential
		r.Action = "session.revoke"
		fallthrough
	case "session.revoke", "token.revoke":
		return change(s.q.Update("credentials").Prepared(true).Set(goqu.Record{"revoked": s.now().UnixNano()}).
			Where(scope, goqu.Ex{"id": r.ID, "session": r.Action == "session.revoke", "revoked": nil}).Executor().Exec())
	case "cert.revoke":
		return change(s.q.Update("certs").Prepared(true).Set(goqu.Record{"revoked": s.now().UnixNano()}).
			Where(scope, goqu.Ex{"id": r.ID, "revoked": nil}).Executor().Exec())
	case "cert.list":
		return list(s.owned("certs", scope).SelectAppend(
			goqu.Func("lower", goqu.Func("hex", goqu.C("fingerprint"))).As("fingerprint"), "serial", "issuer"))
	case "session.list", "token.list":
		return list(s.owned("credentials", scope).SelectAppend("touched").Where(goqu.Ex{"session": r.Action == "session.list"}))
	case "token.create":
		if owner == "" || (!p.Root && !p.session) {
			return nil, ErrDenied
		}
		if !validName(r.Name) {
			return nil, errors.New("invalid token name")
		}
		ttl := 90 * 24 * time.Hour
		if r.TTL == "never" {
			ttl = 0
		} else if r.TTL != "" {
			d, err := time.ParseDuration(r.TTL)
			if err != nil || d <= 0 || s.now().Add(d).UnixNano() <= 0 {
				return nil, errors.New("invalid token ttl")
			}
			ttl = d
		}
		return s.grant(owner, r.Name, false, ttl)
	}
	return nil, ErrDenied
}

func (s *Store) passwordUpdate(id string, r Request) (map[string]string, error) {
	if len(r.Password) == 0 || len(r.Password) > 1024 {
		return nil, errors.New("invalid password length")
	}
	salt := make([]byte, 16)
	rand.Read(salt)
	hash := passwordHash(r.Password, salt)
	if id == "" {
		if !validName(r.User) || strings.EqualFold(r.User, "root") {
			return nil, errors.New("invalid user")
		}
		id = "user_" + uuid.NewString()
		if _, err := s.q.Insert("users").Prepared(true).Rows(goqu.Record{
			"id": id, "login": r.User, "salt": salt, "argon2id_v1": hash,
		}).Executor().Exec(); err != nil {
			return nil, errors.New("cannot create user")
		}
		return map[string]string{"id": id, "user": r.User}, nil
	}
	tx, err := s.q.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err = tx.Update("users").Prepared(true).Set(goqu.Record{"salt": salt, "argon2id_v1": hash}).
		Where(goqu.Ex{"id": id}).Executor().Exec(); err != nil {
		return nil, err
	}
	if _, err = tx.Update("credentials").Prepared(true).Set(goqu.Record{"revoked": s.now().UnixNano()}).
		Where(goqu.Ex{"owner": id, "session": 1, "revoked": nil}).Executor().Exec(); err != nil {
		return nil, err
	}
	return map[string]string{"id": id}, tx.Commit()
}

func change(result sql.Result, err error) (map[string]string, error) {
	if err != nil {
		return nil, err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return nil, ErrDenied
	}
	return map[string]string{"status": "ok"}, nil
}

func (s *Store) owned(table string, scope goqu.Ex) *goqu.SelectDataset {
	return s.q.From(goqu.T(table).As("c")).
		Select("c.id", goqu.C("login").As("user"), "name", "created", "expires", "revoked").
		Join(goqu.T("users"), goqu.On(goqu.I("users.id").Eq(goqu.I("c.owner")))).
		Where(scope).Order(goqu.C("created").Asc())
}

func list(ds *goqu.SelectDataset) ([]map[string]string, error) {
	rows, err := ds.Prepared(true).Executor().Query()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	keys, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	values := make([]any, len(keys))
	ptrs := make([]any, len(keys))
	for i := range values {
		ptrs[i] = &values[i]
	}
	out := []map[string]string{}
	for rows.Next() {
		if err = rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		item := map[string]string{}
		for i, v := range values {
			switch x := v.(type) {
			case string:
				item[keys[i]] = x
			case int64:
				item[keys[i]] = time.Unix(0, x).UTC().Format(time.RFC3339Nano)
			}
		}
		out = append(out, item)
	}
	return out, rows.Err()
}
