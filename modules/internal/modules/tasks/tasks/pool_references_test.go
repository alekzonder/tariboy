package tasks

import (
	"context"
	"errors"
	"testing"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

type referenceSource struct {
	PoolReferenceClient
	patches    int
	afterPatch func()
}

func (f *referenceSource) PatchAgentReferences(context.Context, modproto.AgentReferencePatch) (modproto.AgentReferenceResult, error) {
	f.patches++
	if f.afterPatch != nil {
		f.afterPatch()
	}
	return modproto.AgentReferenceResult{Version: "abababababababababababababababab"}, nil
}

func TestPoolReferenceInvalidInputs(t *testing.T) {
	t.Parallel()
	const id = "0123456789abcdef0123456789abcdef"
	ref := modproto.AgentReference{Name: "worker", Incarnation: id}
	agent := modproto.AgentView{Name: ref.Name, Incarnation: id}
	if err := NewService(nil, "", nil).InitPoolReferences(t.Context(), &referenceSource{}, selectionOwnerCheck); err == nil {
		t.Fatal("accepted absent agent source")
	}
	for name, views := range map[string][]modproto.AgentView{
		"missing":           nil,
		"duplicate":         {agent, agent},
		"invalid unrelated": {agent, {Name: "unrelated"}},
	} {
		if _, err := PoolAgentIdentities(views); err == nil {
			t.Errorf("accepted %s registry", name)
		}
	}
	for _, page := range []modproto.AgentReferencePage{
		{Version: id},
		{Version: id, Total: 2, References: []modproto.AgentReference{ref}},
		{Version: id, Total: 2, References: []modproto.AgentReference{ref, ref}},
		{Version: id, Total: 1, References: []modproto.AgentReference{{Name: ref.Name, Incarnation: "abababababababababababababababab"}}},
	} {
		if _, _, err := poolReferenceDelta([]modproto.AgentReference{ref}, page, map[string]string{ref.Name: id}); err == nil {
			t.Errorf("accepted inconsistent remote references %+v", page)
		}
	}
}

func TestPoolReferenceLateConfirmation(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f := &referenceSource{afterPatch: cancel}
	r := &poolReferenceState{client: f, version: "0"}
	err := r.patchLocked(ctx, nil, nil)
	if !errors.Is(err, context.Canceled) || r.version != "" || !r.repair || f.patches != 1 {
		t.Fatalf("late response: err=%v state=%+v", err, r)
	}
}
