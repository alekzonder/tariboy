package storage

import (
	"database/sql"
	"encoding/json"

	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

// Leave room for the watch notification, subscription ID and JSON-RPC envelope.
const PageBytes = rpckit.MaxMessageSize - 4096

// JSONPage reads a prefix of rows stored using json.Marshal on T.
func JSONPage[T any](rows *sql.Rows, err error) ([]T, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	page := []T{}
	used := 1
	for len(page) < 100 && rows.Next() {
		var data []byte
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		used += len(data) + 1
		if used > PageBytes {
			if len(page) == 0 {
				return nil, rpckit.ErrTooLarge
			}
			break
		}
		var item T
		if err := json.Unmarshal(data, &item); err != nil {
			return nil, err
		}
		page = append(page, item)
	}
	return page, rows.Err()
}
