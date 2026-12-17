package schedulerproto

import "testing"

func TestRecipientForChannelFollowsTheMigrationRule(t *testing.T) {
	for channel, want := range map[string]string{
		"":                     "agent:owner",
		"chat:service:bob":     "agent:bob",
		"agent:bob:inbox":      "agent:bob",
		"chat:ops":             "agent:owner",
		"agent:bob:inbox:more": "agent:owner",
		"chat:service:a:b":     "agent:owner",
	} {
		if got := RecipientForChannel("owner", channel); got != want {
			t.Errorf("RecipientForChannel(%q) = %q; want %q", channel, got, want)
		}
	}
}
