# OpenCode Responses WebSocket

OpenCode 2.6.6 requests a WebSocket on its built-in OpenAI Responses
route, including when the base URL points at a loopback proxy. It can
retry over HTTP after a refused upgrade. Explicit HTTP settings must
continue to work. A Chat Completions model keeps its original protocol.

1. Exercise both Codex and named OpenCode routes with a local Responses
   server. Verify continuation, usage, credentials, lease revocation and
   budgets. Reject upgrades on unbound paths, other APIs and legacy leases.
2. Allow the Responses upgrade on verified OpenAI-family routes. Reuse
   the existing relay and leave model and transport selection to the client.
   Keep ChatGPT account routing exclusive to Codex.
3. Check the real OpenCode binary against an isolated loopback provider,
   including HTTP fallback. Run the affected Go suites and Next checks.
   Document what determines the transport and when full inputs are sent.
