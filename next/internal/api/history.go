package api

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"

	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

type historyPageRequest struct {
	ID     string `json:"id"`
	RunID  string `json:"run_id,omitempty"`
	Cursor string `json:"cursor,omitempty"`
}

type historyPage harnesskit.HistoryPage
type historyReader func(context.Context, string, string, string) (harnesskit.HistoryPage, error)

// This checksum detects scope changes. Access is checked on every read.
func historyCursor(owner OperatorIdentity, p historyPageRequest, native string) string {
	data, _ := json.Marshal([]string{"v1", owner.InstallationID, owner.PrincipalID, p.ID, p.RunID, native})
	sum := sha256.Sum256(data)
	return "v1." + base64.RawURLEncoding.EncodeToString(sum[:]) + "." + native
}

func historyPages(read historyReader) func(context.Context, historyPageRequest) (historyPage, error) {
	return func(ctx context.Context, p historyPageRequest) (historyPage, error) {
		owner, _ := ctx.Value(identityKey{}).(OperatorIdentity)
		if owner.PrincipalID == "" || owner.InstallationID == "" {
			return historyPage{}, &rpckit.Error{Code: -32003, Message: "access denied"}
		}
		var cursor string
		if p.Cursor != "" {
			_, rest, _ := strings.Cut(p.Cursor, ".")
			_, cursor, _ = strings.Cut(rest, ".")
			if cursor == "" || len(cursor) > 8192+44 || historyCursor(owner, p, cursor) != p.Cursor {
				return historyPage{}, invalid("Invalid history cursor. Reload the thread.")
			}
		}
		page, err := read(ctx, p.ID, p.RunID, cursor)
		if errors.Is(err, harnesskit.ErrHistoryEventTooLarge) {
			return historyPage{}, &rpckit.Error{Code: -32000, Message: "A history event exceeds the RPC size limit."}
		}
		if cursor != "" && errors.Is(err, harnesskit.ErrInvalid) {
			return historyPage{}, invalid("History changed. Reload the thread.")
		}
		if err != nil {
			return historyPage{}, err
		}
		if page.Next != "" {
			page.Next = historyCursor(owner, p, page.Next)
		}
		if page.Events == nil {
			page.Events = []harnesskit.Event{}
		}
		return historyPage(page), nil
	}
}
