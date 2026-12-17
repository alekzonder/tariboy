// Package operationargs validates operation arguments for the CLI and RPC server.
package operationargs

import (
	"errors"
	"strconv"
	"strings"
	"time"
)

func ParseAge(value string) (time.Duration, error) {
	if value == "" {
		return 0, nil
	}
	if days, ok := strings.CutSuffix(value, "d"); ok {
		n, err := strconv.ParseUint(days, 10, 16)
		if err == nil && n > 0 {
			return time.Duration(n) * 24 * time.Hour, nil
		}
	} else if age, err := time.ParseDuration(value); err == nil && age > 0 {
		return age, nil
	}
	return 0, errors.New("--older-than requires a positive age such as 7d or 24h")
}
