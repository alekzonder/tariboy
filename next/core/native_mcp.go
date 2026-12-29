package core

import (
	"context"
	"errors"
	"slices"
	"strings"

	catalog "github.com/alekzonder/tariboy/next/libs/resourcekit/catalog"
)

func (s *Threads) refreshNative(ctx context.Context, t Thread, e *ThreadEnvironment) error {
	items, err := catalog.Native(ctx, s.r.opts.Environment, catalog.LibraryQuery{CWD: t.CWD, Harness: t.Harness})
	if err != nil {
		return err
	}
	e.Native = items
	for i, item := range items {
		if item.Ref.Kind == "mcp" && item.Status == "native" && slices.Contains(e.disabled[t.Harness], item.Name) {
			e.Native[i].Status = "muted"
		}
	}
	return nil
}

// Harness overrides address a server by name. Keep exclusions across temporary
// config removal, without applying them to another harness after a thread edit.
func (e *ThreadEnvironment) toggleNative(harness string, ref ResourceRef, enable bool) error {
	for i, item := range e.Native {
		if item.Ref != ref || item.Ref.Kind != "mcp" {
			continue
		}
		if enable && item.Status == "muted" {
			e.disabled[harness] = slices.DeleteFunc(e.disabled[harness], func(name string) bool { return name == item.Name })
			e.Native[i].Status = "native"
			return nil
		}
		if !enable && item.Status == "native" {
			if e.disabled == nil {
				e.disabled = map[string][]string{}
			}
			e.disabled[harness] = append(e.disabled[harness], item.Name)
			e.Native[i].Status = "muted"
			return nil
		}
	}
	return errors.New("native MCP setting changed or unavailable")
}

func (e *ThreadEnvironment) changeResources(harness string, change *EnvironmentChange) error {
	for _, ref := range change.Remove {
		if strings.HasPrefix(ref.SourceID, "native:") {
			if slices.Contains(change.Add, ref) {
				return errors.New("conflicting native MCP change")
			}
			if err := e.toggleNative(harness, ref, false); err != nil {
				return err
			}
			continue
		}
		i := slices.IndexFunc(e.Added, func(item ResourceEntry) bool { return item.Ref == ref })
		if i < 0 {
			return errors.New("only pinned additions may be removed")
		}
		delete(e.locations, resourceKey(e.Added[i]))
		e.Added = slices.Delete(e.Added, i, i+1)
	}
	for _, ref := range change.Add {
		if strings.HasPrefix(ref.SourceID, "native:") {
			if err := e.toggleNative(harness, ref, true); err != nil {
				return err
			}
		}
	}
	return nil
}
