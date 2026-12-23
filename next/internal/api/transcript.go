package api

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/alekzonder/tariboy/next/libs/aiproxy"
	"github.com/alekzonder/tariboy/next/libs/diagnostickit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

type transcriptParams struct {
	Agent     string `json:"agent,omitempty"`
	Iteration string `json:"iteration,omitempty"`
	Thread    string `json:"thread,omitempty"`
	After     int64  `json:"after,omitempty"`
	Raw       bool   `json:"raw,omitempty"`
}

func proxyCommands(a *API, proxy *aiproxy.Proxy) error {
	disabled := diagnostickit.New("proxy.disabled", "AI proxy disabled").WithHint("Usage and transcripts require proxy.enabled on the daemon.")
	return errors.Join(
		bind(a, "daemon.usage", "Show model usage and cost", "", "", func(ctx context.Context, o aiproxy.Owner) (aiproxy.Usage, error) {
			if proxy == nil {
				return aiproxy.Usage{}, disabled
			}
			if o.Thread == "" {
				return proxy.Usage(ctx, o.Agent, o.Iteration)
			}
			if !o.Valid() {
				return aiproxy.Usage{}, &rpckit.Error{Code: -32602, Message: "expected a thread ID without agent or iteration filters"}
			}
			return proxy.UsageOwner(ctx, o)
		}),
		bind(a, "daemon.reindex", "Rebuild the AI proxy request index", "", "", func(ctx context.Context, _ struct{}) (struct{}, error) {
			if proxy == nil {
				return struct{}{}, disabled
			}
			return struct{}{}, proxy.Reindex(ctx)
		}),
		bind(a, "core.transcript", "Read AI proxy calls for an iteration or thread", "", "", func(ctx context.Context, p transcriptParams) (aiproxy.Page, error) {
			if proxy == nil {
				return aiproxy.Page{}, disabled
			}
			o := aiproxy.Owner{Agent: p.Agent, Iteration: p.Iteration, Thread: p.Thread}
			if !o.Valid() || p.After < 0 {
				return aiproxy.Page{}, &rpckit.Error{Code: -32602, Message: "expected agent and iteration or a thread ID, with a nonnegative cursor"}
			}
			page, err := proxy.Transcript(ctx, o, p.After, p.Raw)
			if err != nil {
				return aiproxy.Page{}, err
			}
			return fitTranscript(page)
		}),
	)
}

// Leave room for the RPC envelope. Never return a partial call.
func fitTranscript(page aiproxy.Page) (aiproxy.Page, error) {
	for {
		data, err := json.Marshal(page)
		if err != nil || len(data) <= rpckit.MaxMessageSize-4096 {
			return page, err
		}
		if len(page.Calls) < 2 {
			return aiproxy.Page{}, &rpckit.Error{Code: -32000, Message: "transcript call exceeds the RPC size limit, inspect the private transcript on disk"}
		}
		page.Calls = page.Calls[:len(page.Calls)/2]
		page.Next = page.Calls[len(page.Calls)-1].ID
		page.More = true
	}
}
