package store

import (
	"encoding/json"

	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

// Keep room for the host's RPC envelope and access level changes.
const pageBytes = rpckit.MaxMessageSize - 4096

const (
	writeReserve = 256
	// Existing rows can gain reply fields and a longer status during upgrade.
	editReserve = 192
	readReserve = 2 // JSON array brackets for a single-row page.
)

func encodeResult(result any, reserve int) ([]byte, error) {
	data, err := json.Marshal(result)
	if len(data) > pageBytes-reserve {
		return nil, rpckit.ErrTooLarge
	}
	return data, err
}

func fitPage[T any](items []T, err error) ([]T, error) {
	if err != nil {
		return nil, err
	}
	used := 1
	for i, item := range items {
		data, err := encodeResult(item, readReserve)
		if err != nil {
			return nil, err
		}
		used += len(data) + 1
		if used > pageBytes {
			return items[:i], nil
		}
	}
	return items, nil
}
