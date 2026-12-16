package stores

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/alekzonder/tariboy/libs/imagekit"
)

type registration = imagekit.StoreRegistration

// Lock the managed trees with tbox for the full lifetime of a source lease.
func (c *Catalog) lock(ctx context.Context, wait time.Duration) (func(), error) {
	limit := ctx
	if wait > 0 {
		var cancel context.CancelFunc
		limit, cancel = context.WithTimeoutCause(ctx, wait, ErrCatalogBusy)
		defer cancel()
	}
	select {
	case <-limit.Done():
		return nil, context.Cause(limit)
	case catalogMu <- struct{}{}:
	}
	unlock, err := imagekit.StoreRegistry(c.BaseDir).Lock(limit)
	if err != nil {
		<-catalogMu
		if limit.Err() != nil {
			return nil, context.Cause(limit)
		}
		return nil, err
	}
	release := func() { unlock(); <-catalogMu }
	list, restore, err := c.registrations(ctx)
	if err == nil {
		c.entries = nil
		err = c.syncRegistry(ctx, list, restore)
	}
	if err != nil {
		release()
		return nil, err
	}
	return release, nil
}

// Sync makes pre-existing SQL registrations available to tbox at startup,
// and includes tbox changes in a Stores database snapshot.
func (c *Catalog) Sync(ctx context.Context) error {
	release, err := c.lock(ctx, 0)
	if err != nil {
		return err
	}
	release()
	if home := os.Getenv("HOME"); home != "" && os.Getenv("TBOX_HOME") == "" && os.Getenv("TARIBOY_BASE_DIR") == "" && c.BaseDir == filepath.Join(home, ".tariboy", "modules", "stores", "workdir") {
		if err := imagekit.StoreRegistry(c.BaseDir).ImportLegacy(home); err != nil {
			slog.Warn("could not import the previous tbox Store catalog")
		}
	}
	return nil
}

// Registrations skips Git and the catalog lock so status remains available
// during a clone or build. Registry publication is an atomic rename.
func (c *Catalog) Registrations(ctx context.Context) ([]Store, error) {
	list, _, err := c.registrations(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Store, len(list))
	for i, r := range list {
		out[i] = Store{Name: r.Name, Source: r.Source}
	}
	return out, nil
}

func (c *Catalog) registrations(ctx context.Context) ([]registration, bool, error) {
	if c.DB == nil {
		return nil, false, errDatabaseUnavailable
	}
	list, err := imagekit.StoreRegistry(c.BaseDir).List()
	if err != nil {
		return nil, false, err
	}
	seen := make(map[string]registration, len(list))
	for _, r := range list {
		if err := checkRegistration(r); err != nil {
			return nil, false, err
		}
		if _, ok := seen[r.Name]; ok {
			return nil, false, ErrExists
		}
		seen[r.Name] = r
	}
	restore := list == nil
	// No file means a legacy installation or a restored DB-only snapshot.
	rows, err := c.DB.QueryContext(ctx, `SELECT name,source,ref,registration_id,source_kind FROM image_stores WHERE registration_id='' OR ? ORDER BY name`, list == nil)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	for rows.Next() {
		var s registration
		if err := rows.Scan(&s.Name, &s.Source, &s.Ref, &s.ID, &s.Kind); err != nil {
			return nil, false, err
		}
		if other, ok := seen[s.Name]; ok {
			if other.Source == s.Source && other.Ref == s.Ref {
				continue
			}
			return nil, false, fmt.Errorf("%w: conflicting legacy Store %s", ErrExists, s.Name)
		}
		if s.Kind == "" {
			s.Kind = imagekit.StoreGit
			if filepath.IsAbs(s.Source) {
				s.Kind = imagekit.StoreDir
			}
		}
		if err := checkRegistration(s); err != nil {
			return nil, false, err
		}
		list = append(list, s)
		restore = true
	}
	return list, restore, rows.Err()
}

func checkRegistration(s registration) error {
	if err := validName(s.Name); err != nil {
		return err
	}
	if err := validRef(s.Ref); err != nil {
		return err
	}
	kind, _, err := classifySource(s.Source)
	if err != nil {
		return err
	}
	switch s.Kind {
	case imagekit.StoreDir:
		if kind == sourceLocal && s.Ref == "" {
			return nil
		}
	case imagekit.StoreGit:
		if kind == sourceGit {
			return nil
		}
	case imagekit.StoreURL:
		if kind == sourceGit && s.Ref == "" && imagekit.IsArchiveURL(s.Source) {
			return nil
		}
	}
	return ErrInvalid
}

// stores.json owns registrations. SQL retains the policy for the lifetime
// of one registration and a recoverable copy for the module snapshot.
func (c *Catalog) syncRegistry(ctx context.Context, list []registration, save bool) error {
	for i := range list {
		if list[i].ID == "" {
			list[i].ID = rand.Text()
			save = true
		}
	}
	tx, err := c.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := projectCatalog(ctx, tx, list); err != nil {
		return err
	}
	if save {
		if err := imagekit.StoreRegistry(c.BaseDir).Save(list); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		if save && c.entries != nil {
			return errors.Join(err, imagekit.StoreRegistry(c.BaseDir).Save(c.entries))
		}
		return err
	}
	c.entries = list
	return nil
}

func (c *Catalog) updateCheckout(ctx context.Context, s Store) error {
	list := slices.Clone(c.entries)
	for i, r := range list {
		if r.Name == s.Name {
			list[i].Ref = s.Ref
			list[i].Commit = withCommit(ctx, s).Commit
			return c.syncRegistry(ctx, list, true)
		}
	}
	return ErrNotFound
}

func projectCatalog(ctx context.Context, tx *sql.Tx, list []registration) error {
	rows, err := tx.QueryContext(ctx, `SELECT name,source,ref,registration_id,source_kind FROM image_stores`)
	if err != nil {
		return err
	}
	defer rows.Close()
	existing := make(map[string]registration)
	for rows.Next() {
		var r registration
		if err := rows.Scan(&r.Name, &r.Source, &r.Ref, &r.ID, &r.Kind); err != nil {
			return err
		}
		existing[r.Name] = r
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, r := range list {
		old, ok := existing[r.Name]
		delete(existing, r.Name)
		if ok && old.ID == r.ID && old.Ref == r.Ref && old.Source == r.Source && old.Kind == r.Kind {
			continue
		}
		query := `INSERT OR REPLACE INTO image_stores(name,source,ref,registration_id,source_kind) VALUES(?,?,?,?,?)`
		if ok && (old.ID == "" || old.ID == r.ID) && old.Source == r.Source {
			query = `UPDATE image_stores SET ref=?3,registration_id=?4,source_kind=?5 WHERE name=?1`
		}
		if _, err := tx.ExecContext(ctx, query, r.Name, r.Source, r.Ref, r.ID, r.Kind); err != nil {
			return err
		}
	}
	for name := range existing {
		result, err := tx.ExecContext(ctx, `DELETE FROM image_stores WHERE name=?`, name)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return fmt.Errorf("remove Store %q: deleted %d registrations, want 1", name, n)
		}
	}
	return nil
}
