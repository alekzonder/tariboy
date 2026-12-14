package compose

import (
	"context"
	"net/http"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
)

func (m *Module) onboardingCommands() []modkit.Command {
	return []modkit.Command{
		modkit.WithResult[OnboardingStatus](modkit.Command{
			Command: modproto.Command{
				Path:    "onboarding.status",
				Summary: "Report the first-run state: default Store, starter image, harness CLIs and agent count",
				Args:    []modproto.Arg{{Name: "refresh", Flag: "refresh", Type: modproto.ArgBool, Help: "look up the harness CLIs again instead of the 5-minute cache"}},
				HTTP:    &modproto.HTTPRoute{Method: http.MethodGet, Path: "/api/onboarding"},
			},
			Handler: m.command((*state).onboardingStatus),
		}),
		modkit.WithResult[OnboardingStatus](modkit.Command{
			Command: modproto.Command{
				Path:    "onboarding.retry",
				Summary: "Register the default Store and build the starter image again when they are missing",
				HTTP:    &modproto.HTTPRoute{Method: http.MethodPost, Path: "/api/onboarding/retry"},
			},
			Handler: m.command((*state).onboardingRetry),
		}),
	}
}

var errNoOnboarding = modkit.Error{Code: "no_onboarding", Msg: "onboarding is not available", Status: http.StatusServiceUnavailable}

func (s *state) onboardingStatus(ctx context.Context, p modkit.Params) (any, error) {
	if s.setup == nil {
		return nil, errNoOnboarding
	}
	refresh, _ := p["refresh"].(bool)
	return s.setup.status(ctx, refresh)
}

func (s *state) onboardingRetry(ctx context.Context, _ modkit.Params) (any, error) {
	if s.setup == nil {
		return nil, errNoOnboarding
	}
	s.setup.retry()
	return s.setup.status(ctx, false)
}
