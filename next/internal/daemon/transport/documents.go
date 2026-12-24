package transport

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"

	"github.com/alekzonder/tariboy/next/internal/contract"
	"github.com/alekzonder/tariboy/next/libs/moduleproto"
)

func (s *Server) modules() map[string]moduleproto.Contract {
	if s.services == nil {
		return nil
	}
	return s.services.Contracts()
}

func (s *Server) document(path string) ([]byte, int) {
	if path == "/openapi.json" {
		data, err := OpenAPI(s.access.Kind)
		if err != nil {
			return nil, 500
		}
		return data, 200
	}
	owner := "core"
	sources := map[string]contract.Source{}
	if path != "/openrpc.json" && path != "/api/core/openrpc.json" {
		owner = strings.TrimSuffix(strings.TrimPrefix(path, "/api/modules/"), "/openrpc.json")
		if !moduleproto.ValidName(owner) || owner == "core" {
			return nil, 404
		}
	}
	if owner == "core" {
		src, err := s.coreSource()
		if err != nil {
			return nil, 500
		}
		sources["core"] = src
	}
	if path == "/api/core/openrpc.json" {
		return encodeDocument(owner, sources)
	}
	for range 2 {
		snapshot := s.modules()
		all := map[string]contract.Source{}
		if owner == "core" {
			all[owner] = sources[owner]
		} else if snapshot[owner].Version == "" {
			return nil, 404
		}
		for name, c := range snapshot {
			if name == owner || owner == "core" {
				all[name] = contract.Source{Version: c.Version, Methods: c.Methods}
			}
		}
		data, status := encodeDocument(owner, all)
		if reflect.DeepEqual(snapshot, s.modules()) {
			return data, status
		}
	}
	return nil, 503
}

func encodeDocument(owner string, sources map[string]contract.Source) ([]byte, int) {
	doc, err := contract.Build(owner, sources)
	if err != nil {
		return nil, 500
	}
	data, err := json.Marshal(doc)
	if err != nil {
		return nil, 500
	}
	return data, 200
}

func (s *Server) serveContract(w http.ResponseWriter, q *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	data, status := s.document(q.URL.Path)
	c, ok := q.Context().Value(credentialsKey{}).(credentials)
	if !ok || c.verify == nil || !c.verify(false) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if status != http.StatusOK {
		w.WriteHeader(status)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(data)
}
