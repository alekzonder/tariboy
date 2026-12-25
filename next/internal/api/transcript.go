package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/alekzonder/tariboy/next/core"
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

func accounting(ctx context.Context, r *core.Runtime, thread string) (string, []string, error) {
	if r == nil || thread == "" {
		return "", nil, nil
	}
	agent, ids, err := r.Threads.Accounting(ctx, thread)
	// Removing a standalone registration leaves its audit records readable.
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, nil
	}
	return agent, ids, err
}

func proxyCommands(a *API, proxy *aiproxy.Proxy, r *core.Runtime) error {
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
			agent, ids, err := accounting(ctx, r, o.Thread)
			if err != nil {
				return aiproxy.Usage{}, err
			}
			if agent != "" {
				return proxy.UsageIterations(ctx, agent, ids)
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
			agent, ids, err := accounting(ctx, r, o.Thread)
			if err != nil {
				return aiproxy.Page{}, err
			}
			var page aiproxy.Page
			if agent != "" {
				page, err = proxy.TranscriptIterations(ctx, agent, ids, p.After, p.Raw)
			} else {
				page, err = proxy.Transcript(ctx, o, p.After, p.Raw)
			}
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
