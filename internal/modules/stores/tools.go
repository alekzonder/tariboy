package stores

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
)

func (m *Module) buildImage(w http.ResponseWriter, r *http.Request) {
	s, ctx, done := m.begin(r.Context())
	if s == nil {
		modkit.WriteError(w, unavailable)
		return
	}
	defer done()
	defer interruptOnCancel(w, r.WithContext(ctx))()

	req, err := agentImageRequest(w, r)
	if err != nil {
		modkit.WriteError(w, err)
		return
	}
	result, err := s.core.BuildAgentImage(ctx, req)
	if err != nil {
		modkit.WriteError(w, callbackError(err))
		return
	}
	modkit.WriteOK(w, result)
}

func agentImageRequest(w http.ResponseWriter, r *http.Request) (modproto.AgentImageBuildRequest, error) {
	var req modproto.AgentImageBuildRequest
	caller, _, agent, _ := modkit.Identity(r)
	if caller != "agent" || agent == "" {
		return req, modkit.Error{Status: http.StatusForbidden, Code: "forbidden", Msg: "agent identity required"}
	}

	const limit = 1 << 20
	tooLarge := modkit.Error{Status: http.StatusRequestEntityTooLarge, Code: "too_large", Msg: "request body exceeds the size limit"}
	if r.ContentLength > limit {
		return req, tooLarge
	}
	var body struct{ Name, Tag, Path string }
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit)).Decode(&body)
	if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
		return req, tooLarge
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return req, modkit.Error{Code: "bad_json", Msg: "request body is not valid JSON"}
	}
	if body.Name == "" || body.Path == "" {
		return req, modkit.Error{Code: "missing_args", Msg: "name and path are required"}
	}
	// Core resolves the source in the agent's workdir and selects the default tags.
	return modproto.AgentImageBuildRequest{Agent: agent, Name: body.Name, Tag: body.Tag, Path: body.Path}, nil
}
