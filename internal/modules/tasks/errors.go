package tasksmodule

import (
	"errors"
	"net/http"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
)

// internalErrorMsg is the only text an unmapped error sends to a caller, the
// text of the daemon's operator API; the error itself goes to the log.
const internalErrorMsg = "internal error, see daemon log"

// answer maps the error of the command at path to the answer the daemon's
// operator API gave for it: a task error keeps its status, code, message and
// details; a modkit.Error passes; any other error is logged under the
// command path and answered 500 internal without its text.
func (m *Module) answer(path string, err error) error {
	if err == nil {
		return nil
	}
	var te *tasks.Error
	if errors.As(err, &te) && te != nil {
		return modkit.Error{Status: te.Status, Code: te.Code, Msg: te.Msg, Data: te.Data}
	}
	var me modkit.Error
	if errors.As(err, &me) {
		return me
	}
	m.cfg.Log.Error("request failed", "scope", path, "err", err)
	return modkit.Error{Status: http.StatusInternalServerError, Code: "internal", Msg: internalErrorMsg}
}
