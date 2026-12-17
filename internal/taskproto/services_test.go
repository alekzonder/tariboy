package taskproto

import (
	"context"
	"errors"
	"net/http"
	"testing"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func TestServicesUnavailable(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		services Services
		module   string
	}{
		{Services{}, "tasks"},
		{Services{Module: "other"}, "other"},
	} {
		err := tc.services.call(t.Context(), "some.route", nil, nil)
		var serviceErr *modproto.ServiceError
		if !errors.As(err, &serviceErr) || serviceErr.Status != http.StatusServiceUnavailable ||
			serviceErr.Code != modproto.CodeModuleUnavailable || serviceErr.Msg != "module "+tc.module+" is unavailable" || serviceErr.Data != nil {
			t.Fatalf("call with no provider = %#v", err)
		}
	}
}

func TestServicesCall(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	wantErr := errors.New("call failed")
	in, out := new(int), new(int)
	for _, module := range []string{"", "other"} {
		wantModule := module
		if wantModule == "" {
			wantModule = "tasks"
		}
		s := Services{Module: module, Call: func(c context.Context, m, name string, i, o any) error {
			if c != ctx || m != wantModule || name != "some.route" || i != in || o != out {
				t.Errorf("call = (%v, %q, %q, %v, %v)", c, m, name, i, o)
			}
			return wantErr
		}}
		if err := s.call(ctx, "some.route", in, out); err != wantErr {
			t.Fatalf("call error = %v, want %v", err, wantErr)
		}
	}
}
