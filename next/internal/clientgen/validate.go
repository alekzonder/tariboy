package clientgen

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/alekzonder/tariboy/next/internal/contract"
)

// Reject ambiguous documents before decoding them into Go maps.
func checkJSON(data []byte) error {
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	budget := 500000
	var visit func(int) error
	visit = func(depth int) error {
		budget--
		if depth > 128 || budget < 0 {
			return fmt.Errorf("document too complex")
		}
		t, err := d.Token()
		if err != nil {
			return err
		}
		if t != json.Delim('{') && t != json.Delim('[') {
			return nil
		}
		seen := map[string]bool{}
		for d.More() {
			if t == json.Delim('{') {
				k, err := d.Token()
				if err != nil {
					return err
				}
				name, ok := k.(string)
				if !ok || seen[name] {
					return fmt.Errorf("invalid or duplicate key %q", name)
				}
				seen[name] = true
			}
			if err := visit(depth + 1); err != nil {
				return err
			}
		}
		_, err = d.Token()
		return err
	}
	return visit(0)
}

func checkNames(ops []operation) error {
	methods, groups := map[string]bool{}, map[string]string{}
	for _, op := range ops {
		prefix := ""
		for i, part := range op.parts {
			if !ident.MatchString(part) {
				return fmt.Errorf("invalid method %q", op.name)
			}
			parent := prefix
			prefix += title(part)
			if methods[prefix] {
				return fmt.Errorf("conflicting method %s", op.name)
			}
			if i != len(op.parts)-1 {
				group := strings.Join(op.parts[:i+1], ".")
				if other := groups[prefix]; other != "" && other != group {
					return fmt.Errorf("conflicting group %s", group)
				}
				groups[prefix] = group
				continue
			}
			if groups[prefix] != "" {
				return fmt.Errorf("conflicting method %s", op.name)
			}
			methods[prefix] = true
			var helpers []string
			if op.event != nil {
				helpers = append(helpers, parent+"Stream"+op.leaf())
			}
			if op.watch {
				helpers = append(helpers, parent+"Watch"+op.leaf())
			}
			if op.name == "core.thread.watch" {
				helpers = append(helpers, parent+"WatchEvents")
			}
			for _, helper := range helpers {
				if methods[helper] || groups[helper] != "" {
					return fmt.Errorf("conflicting helper %s", helper)
				}
				methods[helper] = true
			}
		}
	}
	return nil
}

func validWatch(owner string, m contract.Method) bool {
	w := m.Watch
	if w == nil {
		return true
	}
	if w.Subscribe != "daemon.watch" || w.Notify != "daemon.changed" || w.Cancel != "daemon.unwatch" || m.Direction != "" || !slices.Contains(m.Transports, "ws") {
		return false
	}
	if owner == "core" {
		return len(w.Events) == 0
	}
	seen := map[string]bool{}
	for _, event := range w.Events {
		local, ok := strings.CutPrefix(event, owner+".")
		if !ok || !ownerName.MatchString(local) || seen[event] {
			return false
		}
		seen[event] = true
	}
	return len(seen) > 0
}
