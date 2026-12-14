package stores

import "context"

// Registrations reads only Store names and sources. It skips Git and the
// catalog lock so status remains available during a clone or build.
func (c *Catalog) Registrations(ctx context.Context) ([]Store, error) {
	if c.DB == nil {
		return nil, errDatabaseUnavailable
	}
	rows, err := c.DB.QueryContext(ctx, `SELECT name, source FROM image_stores`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Store
	for rows.Next() {
		var st Store
		if err := rows.Scan(&st.Name, &st.Source); err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
