package plugins

import "github.com/alekzonder/tariboy/internal/modproto"

// StoresOperatorDeadlines returns fresh host rules for verified Stores.
func StoresOperatorDeadlines() map[string]modproto.OperatorDeadline {
	return map[string]modproto.OperatorDeadline{
		"POST /api/stores":                   modproto.DeadlineCaller,
		"GET /api/stores":                    modproto.DeadlineCaller,
		"GET /api/stores/{name}":             modproto.DeadlineCaller,
		"POST /api/stores/{name}/refresh":    modproto.DeadlineCaller,
		"POST /api/stores/{name}/auto":       modproto.DeadlineCaller,
		"POST /api/stores/{name}/ref":        modproto.DeadlineCaller,
		"DELETE /api/stores/{name}":          modproto.DeadlineCaller,
		"GET /api/images/{ref}/export":       modproto.DeadlineCaller,
		"POST /api/image-imports":            modproto.DeadlineCaller,
		"POST /api/image-imports/{id}/apply": modproto.DeadlineCaller,
	}
}
