package api

import (
	"encoding/json"
	"net/http"

	"github.com/alekzonder/tariboy/internal/apierror"
)

type UserError = apierror.UserError

func WriteOK(w http.ResponseWriter, result any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": result})
}

func WriteErr(w http.ResponseWriter, status int, code, msg string) {
	WriteErrData(w, status, code, msg, nil)
}

func WriteErrData(w http.ResponseWriter, status int, code, msg string, data map[string]any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	errBody := map[string]any{"code": code, "message": msg}
	if len(data) > 0 {
		errBody["details"] = data
	}
	json.NewEncoder(w).Encode(map[string]any{
		"ok":    false,
		"error": errBody,
	})
}
