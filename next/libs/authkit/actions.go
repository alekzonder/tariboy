package authkit

import (
	"crypto/rand"
	"errors"
	"strings"
	"time"
	"unicode"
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
			return s.list("SELECT id,login AS user FROM users ORDER BY login")
		case "user.create":
			return s.passwordUpdate("", r)
		}
		p.ID = ""
		if r.User != "" {
			if err := s.db.QueryRow("SELECT id FROM users WHERE login=?", r.User).Scan(&p.ID); err != nil {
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
			result, err := s.change("DELETE FROM users WHERE id=?", p.ID)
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
		return s.change("UPDATE credentials SET revoked=? WHERE id=? AND session=? AND (?='' OR owner=?) AND revoked IS NULL", s.now().UnixNano(), r.ID, r.Action == "session.revoke", owner, owner)
	case "cert.revoke":
		return s.change("UPDATE certs SET revoked=? WHERE id=? AND (?='' OR owner=?) AND revoked IS NULL", s.now().UnixNano(), r.ID, owner, owner)
	case "cert.list":
		return s.list(`SELECT c.id,login AS user,name,lower(hex(fingerprint)) AS fingerprint,serial,issuer,created,expires,revoked
 FROM certs c JOIN users u ON u.id=c.owner WHERE (?='' OR owner=?) ORDER BY created`, owner, owner)
	case "session.list", "token.list":
		return s.list(`SELECT c.id,login AS user,name,created,touched,expires,revoked FROM credentials c JOIN users u ON u.id=c.owner
 WHERE session=? AND (?='' OR owner=?) ORDER BY created`, r.Action == "session.list", owner, owner)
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
		id = rand.Text()
		if _, err := s.db.Exec("INSERT INTO users VALUES(?,?,?,?)", id, r.User, salt, hash); err != nil {
			return nil, errors.New("cannot create user")
		}
		return map[string]string{"id": id, "user": r.User}, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err = tx.Exec("UPDATE users SET salt=?,argon2id_v1=? WHERE id=?", salt, hash, id); err != nil {
		return nil, err
	}
	if _, err = tx.Exec("UPDATE credentials SET revoked=? WHERE owner=? AND session=1 AND revoked IS NULL", s.now().UnixNano(), id); err != nil {
		return nil, err
	}
	return map[string]string{"id": id}, tx.Commit()
}

func (s *Store) change(query string, args ...any) (map[string]string, error) {
	result, err := s.db.Exec(query, args...)
	if err != nil {
		return nil, err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return nil, ErrDenied
	}
	return map[string]string{"status": "ok"}, nil
}

func (s *Store) list(query string, args ...any) ([]map[string]string, error) {
	rows, err := s.db.Query(query, args...)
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
