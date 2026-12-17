package compose

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/client"
	"github.com/alekzonder/tariboy/internal/taskproto"
)

type taskQueueComposeCaller struct {
	*fakeCaller
	queues map[string]taskproto.Queue
	pools  map[string]map[string]taskproto.AgentPool
	// env and secrets hold the queue values by queue and key; a key is
	// either env or a secret, as in the daemon's one table.
	env       map[string]map[string]string
	secrets   map[string]map[string]string
	globalEnv map[string][]string
	triggers  map[string][]taskproto.QueueWorkflowTrigger
}

func newTaskQueueComposeCaller() *taskQueueComposeCaller {
	return &taskQueueComposeCaller{fakeCaller: newFake(), queues: map[string]taskproto.Queue{}, pools: map[string]map[string]taskproto.AgentPool{},
		env: map[string]map[string]string{}, secrets: map[string]map[string]string{}, globalEnv: map[string][]string{},
		triggers: map[string][]taskproto.QueueWorkflowTrigger{}}
}

// applyQueueFields sets the optional queue fields a create or update body
// carries; owners are normalized as the daemon does.
func applyQueueFields(q *taskproto.Queue, b map[string]any) {
	if v, ok := b["name"].(string); ok {
		q.Name = v
	}
	if v, ok := b["description"].(string); ok {
		q.Description = v
	}
	if v, ok := b["owners"].([]string); ok {
		q.Owners = normalizeAgentNames(v)
	}
	if v, ok := b["responsible_agent"].(string); ok {
		q.ResponsibleAgent = v
	}
}

func (f *taskQueueComposeCaller) setValue(route string, body any, secret bool) json.RawMessage {
	parts := strings.Split(route, "/")
	queue, key := parts[3], parts[5]
	value := body.(map[string]any)["value"].(string)
	set, other := f.env, f.secrets
	if secret {
		set, other = f.secrets, f.env
	}
	if set[queue] == nil {
		set[queue] = map[string]string{}
	}
	set[queue][key] = value
	delete(other[queue], key)
	return mustJSON(map[string]any{"queue": queue, "key": key})
}

func (f *taskQueueComposeCaller) Call(method, route string, body any) (json.RawMessage, error) {
	f.calls = append(f.calls, method+" "+route)
	f.bodies = append(f.bodies, body)
	if err := f.fail[method+" "+route]; err != nil {
		return nil, err
	}
	queue := ""
	if parts := strings.Split(route, "/"); len(parts) > 3 {
		queue = parts[3]
	}
	switch {
	case method == "GET" && route == "/api/task-queues":
		items := []taskproto.Queue{}
		for _, item := range f.queues {
			items = append(items, item)
		}
		return mustJSON(map[string]any{"queues": items, "count": len(items)}), nil
	case method == "GET" && route == "/api/task-queues/"+queue:
		q, ok := f.queues[queue]
		if !ok {
			return nil, &client.APIError{Code: "not_found", Msg: "queue not found"}
		}
		return mustJSON(q), nil
	case method == "POST" && route == "/api/task-queues":
		b := body.(map[string]any)
		prefix := b["prefix"].(string)
		q := taskproto.Queue{Prefix: prefix, Revision: 1}
		applyQueueFields(&q, b)
		f.queues[prefix] = q
		return mustJSON(q), nil
	case method == "PATCH" && route == "/api/task-queues/"+queue:
		b := body.(map[string]any)
		q := f.queues[queue]
		if b["revision"] != q.Revision {
			return nil, &client.APIError{Code: "revision_conflict", Msg: fmt.Sprintf("revision %v is stale; current %d", b["revision"], q.Revision)}
		}
		applyQueueFields(&q, b)
		q.Revision++
		f.queues[queue] = q
		return mustJSON(q), nil
	case method == "GET" && route == "/api/task-queues/"+queue+"/env":
		items := []taskproto.QueueEnvVar{}
		for key, value := range f.env[queue] {
			items = append(items, taskproto.QueueEnvVar{Key: key, Value: value})
		}
		return mustJSON(map[string]any{"env": items, "count": len(items)}), nil
	case method == "PUT" && strings.HasPrefix(route, "/api/task-queues/"+queue+"/env/"):
		return f.setValue(route, body, false), nil
	case method == "GET" && route == "/api/task-queues/"+queue+"/secrets":
		items := []taskproto.QueueSecretInfo{}
		for key := range f.secrets[queue] {
			items = append(items, taskproto.QueueSecretInfo{Key: key})
		}
		return mustJSON(map[string]any{"secrets": items, "count": len(items), "global_env": f.globalEnv[queue]}), nil
	case method == "PUT" && strings.HasPrefix(route, "/api/task-queues/"+queue+"/secrets/"):
		return f.setValue(route, body, true), nil
	case method == "GET" && route == "/api/task-queues/"+queue+"/workflow-triggers":
		items := append([]taskproto.QueueWorkflowTrigger{}, f.triggers[queue]...)
		return mustJSON(map[string]any{"items": items, "count": len(items)}), nil
	case method == "POST" && route == "/api/task-queues/"+queue+"/workflow-triggers":
		b := body.(map[string]any)
		item := taskproto.QueueWorkflowTrigger{ID: int64(len(f.triggers[queue]) + 1), Queue: queue, Pattern: b["pattern"].(string),
			CorrelationKey: b["correlation_key"].(string), Action: b["action"].(string), Enabled: true}
		f.triggers[queue] = append(f.triggers[queue], item)
		return mustJSON(item), nil
	case method == "GET" && strings.HasSuffix(route, "/pools"):
		queue := strings.Split(route, "/")[3]
		items := []taskproto.AgentPool{}
		for _, item := range f.pools[queue] {
			items = append(items, item)
		}
		return mustJSON(map[string]any{"items": items, "count": len(items)}), nil
	case method == "PATCH" && strings.Contains(route, "/pools/"):
		parts := strings.Split(route, "/")
		queue, pool := parts[3], parts[5]
		b := body.(map[string]any)
		// The daemon binds a pool only to agents that exist (requireAgentsExist).
		for _, name := range b["agents"].([]string) {
			if f.agents[name] == nil {
				return nil, fmt.Errorf("pool %s/%s: agent %s does not exist", queue, pool, name)
			}
		}
		if f.pools[queue] == nil {
			f.pools[queue] = map[string]taskproto.AgentPool{}
		}
		item := f.pools[queue][pool]
		item.Queue, item.Name = queue, pool
		item.Revision++
		item.Agents = append([]string(nil), b["agents"].([]string)...)
		f.pools[queue][pool] = item
		return mustJSON(item), nil
	default:
		// Undo the recording above because fakeCaller records its own calls.
		f.calls = f.calls[:len(f.calls)-1]
		f.bodies = f.bodies[:len(f.bodies)-1]
		return f.fakeCaller.Call(method, route, body)
	}
}

// fakeCaller records requests and serves canned agent/group/budget state, so
// the reconciler can be exercised without a daemon. It is stateful: POSTed
// groups and budgets are recorded and returned on later GETs, so a second Up
// sees the state the first Up created (the daemon's create-or-update / set
// semantics modelled faithfully).
type fakeCaller struct {
	calls   []string
	bodies  []any // parallel to calls: the raw body/query passed to Call for calls[i]
	agents  map[string]map[string]any
	groups  map[string]map[string]any
	budgets map[string]map[string]any // keyed by scope, in budget.ls shape
	logsFor func(name string) json.RawMessage
	// fail makes the named "METHOD route" call return its error, so a test
	// can fail one action and watch the rest of the reconcile continue.
	fail map[string]error
	// images maps NAME:TAG to the digest the daemon stores; a build of NAME
	// stores buildDigest[NAME] (default "digest-NAME") under NAME:latest.
	images      map[string]string
	buildDigest map[string]string
}

func newFake() *fakeCaller {
	return &fakeCaller{
		agents:  map[string]map[string]any{},
		groups:  map[string]map[string]any{},
		budgets: map[string]map[string]any{},
		images:  map[string]string{},
	}
}

func (f *fakeCaller) Call(method, route string, body any) (json.RawMessage, error) {
	f.calls = append(f.calls, method+" "+route)
	f.bodies = append(f.bodies, body)
	if err := f.fail[method+" "+route]; err != nil {
		return nil, err
	}
	if raw, ok, err := f.agentSettingCall(method, route, body); ok {
		return raw, err
	}
	switch {
	case method == "GET" && route == "/api/agents":
		rows := []map[string]any{}
		for _, a := range f.agents {
			rows = append(rows, a)
		}
		return mustJSON(map[string]any{"agents": rows, "count": len(rows)}), nil
	case method == "GET" && route == "/api/groups":
		rows := []map[string]any{}
		for _, g := range f.groups {
			rows = append(rows, g)
		}
		return mustJSON(map[string]any{"groups": rows, "count": len(rows)}), nil
	case method == "GET" && route == "/api/budgets":
		rows := []map[string]any{}
		for _, b := range f.budgets {
			rows = append(rows, b)
		}
		return mustJSON(map[string]any{"budgets": rows, "count": len(rows)}), nil
	case method == "POST" && route == "/api/images/build":
		name := body.(map[string]any)["name"].(string)
		digest := f.buildDigest[name]
		if digest == "" {
			digest = "digest-" + name
		}
		f.images[name+":latest"] = digest
		return mustJSON(map[string]any{"name": name, "tag": "latest", "digest": digest}), nil
	case method == "GET" && strings.HasPrefix(route, "/api/images/"):
		ref := strings.TrimPrefix(route, "/api/images/")
		digest, ok := f.images[ref]
		if !ok {
			return nil, &client.APIError{Code: "not_found", Msg: "image " + ref + " not found"}
		}
		name, tag, _ := strings.Cut(ref, ":")
		return mustJSON(map[string]any{"name": name, "tag": tag, "digest": digest}), nil
	case method == "POST" && strings.HasPrefix(route, "/api/groups/") && strings.HasSuffix(route, "/assign"):
		group := strings.Split(route, "/")[3]
		name := body.(map[string]any)["agent"].(string)
		a := f.agents[name]
		if a == nil {
			return nil, fmt.Errorf("agent %s not found", name)
		}
		a["group"] = group
		if f.groups[group] == nil {
			f.groups[group] = map[string]any{"name": group, "lead": ""}
		}
		return mustJSON(map[string]any{"name": group}), nil
	case method == "PATCH" && strings.HasPrefix(route, "/api/groups/") && strings.HasSuffix(route, "/lead"):
		// The daemon only makes a current member the lead.
		group := strings.Split(route, "/")[3]
		lead := body.(map[string]any)["lead"].(string)
		if a := f.agents[lead]; a == nil || a["group"] != group {
			return nil, fmt.Errorf("lead %s is not a member of group %s", lead, group)
		}
		f.groups[group]["lead"] = lead
		return mustJSON(map[string]any{"name": group, "lead": lead}), nil
	case method == "POST" && route == "/api/groups":
		m := body.(map[string]any)
		name := m["name"].(string)
		f.groups[name] = map[string]any{"name": name, "lead": m["lead"]}
		return mustJSON(map[string]any{"name": name}), nil
	case method == "POST" && route == "/api/agents":
		m := body.(map[string]any)
		name := m["name"].(string)
		// The daemon creates every agent stopped; compose starts it after.
		harness, _ := m["harness"].(string)
		if harness == "" {
			harness = "claude" // the daemon's default harness
		}
		env := map[string]any{}
		if list, _ := m["env"].(string); list != "" {
			for pair := range strings.SplitSeq(list, ",") {
				k, v, _ := strings.Cut(pair, "=")
				env[k] = v
			}
		}
		f.agents[name] = map[string]any{"name": name, "state": "stopped",
			"group": m["group"], "image": m["image"], "cwd": m["cwd"], "enabled": false, "harness": harness,
			"env": env, "interactive": m["interactive"]}
		for _, key := range []string{"model", "effort", "hard_timeout_s", "ai_stall_timeout_s", "user_prompt",
			"messages_batch", "messages_max_queue", "alias", "notes", "color"} {
			if v, ok := m[key]; ok {
				f.agents[name][key] = v
			}
		}
		// The daemon gives an agent on a schema-v2 image the capabilities of the
		// image and ignores the requested ones (resolveRunCapabilities).
		f.agents[name]["capabilities"] = []string{"image-capability"}
		return mustJSON(map[string]any{"name": name}), nil
	case method == "POST" && strings.HasSuffix(route, "/env"):
		name := route[len("/api/agents/") : len(route)-len("/env")]
		if a := f.agents[name]; a != nil {
			a["env"] = body.(map[string]any)["value"]
		}
		return mustJSON(map[string]any{"name": name}), nil
	case method == "POST" && strings.HasSuffix(route, "/interactive"):
		name := route[len("/api/agents/") : len(route)-len("/interactive")]
		if a := f.agents[name]; a != nil {
			a["interactive"] = body.(map[string]any)["value"]
		}
		return mustJSON(map[string]any{"name": name}), nil
	case method == "POST" && strings.HasSuffix(route, "/harness"):
		name := route[len("/api/agents/") : len(route)-len("/harness")]
		if a := f.agents[name]; a != nil {
			a["harness"] = body.(map[string]any)["value"]
		}
		return mustJSON(map[string]any{"name": name}), nil
	case strings.HasPrefix(route, "/api/agents/") && strings.HasSuffix(route, "/image") && (method == "GET" || method == "POST"):
		// The image is set as pending and adopted on the next iteration, so
		// the live list view keeps the current image.
		name := route[len("/api/agents/") : len(route)-len("/image")]
		a := f.agents[name]
		if a == nil {
			return nil, fmt.Errorf("agent %s not found", name)
		}
		if method == "POST" {
			a["pending_image"] = body.(map[string]any)["image"]
		}
		pending, _ := a["pending_image"].(string)
		return mustJSON(map[string]any{"name": name, "pending": map[string]any{"ref": pending}}), nil
	case method == "POST" && len(route) > 5 && route[len(route)-4:] == "/cwd":
		name := route[len("/api/agents/") : len(route)-len("/cwd")]
		m := body.(map[string]any)
		if a := f.agents[name]; a != nil {
			a["cwd"] = m["value"]
		}
		return mustJSON(map[string]any{"name": name, "cwd": m["value"]}), nil
	case method == "POST" && strings.HasSuffix(route, "/loop/timeout"):
		name := route[len("/api/agents/") : len(route)-len("/loop/timeout")]
		m := body.(map[string]any)
		if a := f.agents[name]; a != nil {
			a["timeout_s"] = m["value"]
		}
		return mustJSON(map[string]any{"name": name, "timeout_s": m["value"]}), nil
	case method == "POST" && strings.HasSuffix(route, "/loop/interval"):
		name := route[len("/api/agents/") : len(route)-len("/loop/interval")]
		if a := f.agents[name]; a != nil {
			a["interval_s"] = body.(map[string]any)["value"]
		}
		return mustJSON(map[string]any{"name": name}), nil
	case method == "POST" && strings.HasSuffix(route, "/loop/on-timeout"):
		name := route[len("/api/agents/") : len(route)-len("/loop/on-timeout")]
		if a := f.agents[name]; a != nil {
			a["on_timeout"] = body.(map[string]any)["value"]
		}
		return mustJSON(map[string]any{"name": name}), nil
	case method == "POST" && strings.HasSuffix(route, "/loop/on-error"):
		name := route[len("/api/agents/") : len(route)-len("/loop/on-error")]
		if a := f.agents[name]; a != nil {
			a["on_error"] = body.(map[string]any)["value"]
		}
		return mustJSON(map[string]any{"name": name}), nil
	case method == "POST" && strings.HasSuffix(route, "/loop/max-idle"):
		name := route[len("/api/agents/") : len(route)-len("/loop/max-idle")]
		if a := f.agents[name]; a != nil {
			a["max_idle_iterations"] = body.(map[string]any)["value"]
		}
		return mustJSON(map[string]any{"name": name}), nil
	case method == "POST" && strings.HasSuffix(route, "/goal-enabled"):
		name := route[len("/api/agents/") : len(route)-len("/goal-enabled")]
		if a := f.agents[name]; a != nil {
			a["goal_enabled"] = body.(map[string]any)["enabled"]
			if a["goal_enabled"] == false {
				a["current_goal_task_key"] = ""
			}
		}
		return mustJSON(map[string]any{"name": name}), nil
	case method == "POST" && strings.HasSuffix(route, "/goal-wait-customer-timeout"):
		name := route[len("/api/agents/") : len(route)-len("/goal-wait-customer-timeout")]
		if a := f.agents[name]; a != nil {
			a["goal_wait_customer_timeout_s"] = body.(map[string]any)["seconds"]
		}
		return mustJSON(map[string]any{"name": name}), nil
	case method == "POST" && strings.HasSuffix(route, "/goal-delivery-cooldown"):
		name := route[len("/api/agents/") : len(route)-len("/goal-delivery-cooldown")]
		if a := f.agents[name]; a != nil {
			a["goal_delivery_cooldown_s"] = body.(map[string]any)["seconds"]
		}
		return mustJSON(map[string]any{"name": name}), nil
	case method == "POST" && (strings.HasSuffix(route, "/start") || strings.HasSuffix(route, "/stop")):
		on := strings.HasSuffix(route, "/start")
		suffix, state := "/stop", "stopped"
		if on {
			suffix, state = "/start", "running"
		}
		name := route[len("/api/agents/") : len(route)-len(suffix)]
		if a := f.agents[name]; a != nil {
			a["enabled"] = on
			a["state"] = state
		}
		return mustJSON(map[string]any{"name": name}), nil
	case method == "POST" && route == "/api/budgets":
		// Model the daemon: parse the string limit-usd/period into the stored
		// budget.ls shape (limit_usd float, period_s int, mode string).
		m := body.(map[string]any)
		scope := m["scope"].(string)
		limit, _ := strconv.ParseFloat(m["limit-usd"].(string), 64)
		periodS := 86400
		if pr, ok := m["period"].(string); ok && pr != "" {
			if d, err := time.ParseDuration(pr); err == nil {
				periodS = int(d.Seconds())
			}
		}
		f.budgets[scope] = map[string]any{"scope": scope, "limit_usd": limit,
			"period_s": periodS, "mode": m["mode"]}
		return mustJSON(map[string]any{"scope": scope}), nil
	case method == "GET" && len(route) > len("/api/agents/") && route[len(route)-5:] == "/logs":
		name := route[len("/api/agents/") : len(route)-len("/logs")]
		if f.logsFor != nil {
			return f.logsFor(name), nil
		}
		return mustJSON(map[string]any{"lines": []string{}, "count": 0}), nil
	case method == "POST" && strings.HasSuffix(route, "/reprovision"):
		name := route[len("/api/agents/") : len(route)-len("/reprovision")]
		if a := f.agents[name]; a != nil {
			// Reprovision re-unpacks the (possibly new) image and restarts the loop.
			if m, ok := body.(map[string]any); ok {
				if img, ok := m["image"].(string); ok && img != "" {
					a["image"] = img
				}
			}
			a["state"] = "running"
			a["enabled"] = true
			delete(a, "image_removed")
		}
		return mustJSON(map[string]any{"name": name, "state": "running"}), nil
	case method == "POST" && len(route) > 6 && route[len(route)-5:] == "/exec":
		return mustJSON(map[string]any{"status": "queued"}), nil
	case method == "DELETE":
		return mustJSON(map[string]any{"removed": true}), nil
	default:
		return mustJSON(map[string]any{"ok": true}), nil
	}
}

func mustJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

func countCalls(f *fakeCaller, want string) int {
	n := 0
	for _, c := range f.calls {
		if c == want {
			n++
		}
	}
	return n
}

// bodyFor returns the body/query recorded for the last call matching
// "METHOD route", or nil if no such call was recorded.
func bodyFor(f *fakeCaller, want string) any {
	for i := len(f.calls) - 1; i >= 0; i-- {
		if f.calls[i] == want {
			return f.bodies[i]
		}
	}
	return nil
}

// hasVolumesTrue reports whether the body is the map[string]string shape
// Runner.Down sends for a group delete, with volumes set to "true".
func hasVolumesTrue(body any) bool {
	m, ok := body.(map[string]string)
	if !ok {
		return false
	}
	return m["volumes"] == "true"
}

// hasPurgeTrue reports whether the body is the map[string]string shape
// Runner.Down sends for an agent delete, with purge set to "true".
func hasPurgeTrue(body any) bool {
	m, ok := body.(map[string]string)
	if !ok {
		return false
	}
	return m["purge"] == "true"
}

// hasKeepTrue reports whether an agent delete body asks the daemon to keep the
// stopped agent row for a later reprovision.
func hasKeepTrue(body any) bool {
	m, ok := body.(map[string]string)
	if !ok {
		return false
	}
	return m["keep"] == "true"
}

// upNoBuild is the reconciler with the local image-build step disabled, so the
// test needs no filesystem image context.
func upNoBuild(t *testing.T, r *Runner, f File) {
	t.Helper()
	r.skipBuild = true
	if err := r.Up(f); err != nil {
		t.Fatalf("up: %v", err)
	}
}

func taskQueueComposeFile() File {
	return File{Version: 1,
		Agents:     map[string]AgentSpec{"dev": {Image: "basic:latest"}},
		TaskQueues: map[string]TaskQueueSpec{"DEV": {Name: "Development", Pools: map[string][]string{"developers": {"dev"}}}},
	}
}

func TestReconcileTaskQueueIsIdempotentAndRebindsPoolDrift(t *testing.T) {
	f := taskQueueComposeFile()
	fc := newTaskQueueComposeCaller()
	r := NewRunner(fc, "", io.Discard)
	upNoBuild(t, r, f)
	if got := fc.queues["DEV"].Name; got != "Development" {
		t.Fatalf("queue name = %q", got)
	}
	if got := fc.pools["DEV"]["developers"].Agents; !slices.Equal(got, []string{"dev"}) {
		t.Fatalf("pool agents = %v", got)
	}
	before := len(fc.calls)
	upNoBuild(t, r, f)
	for _, call := range fc.calls[before:] {
		if strings.HasPrefix(call, "POST /api/task-queues") || strings.HasPrefix(call, "PATCH /api/task-queues") || strings.HasPrefix(call, "PUT /api/task-queues") {
			t.Fatalf("second reconcile mutated task state: %s", call)
		}
	}

	fc.pools["DEV"]["developers"] = taskproto.AgentPool{Queue: "DEV", Name: "developers", Agents: []string{"other"}, Revision: 2}
	before = len(fc.calls)
	upNoBuild(t, r, f)
	if count := countCallsSince(fc.calls, before, "PATCH /api/task-queues/DEV/pools/developers"); count != 1 {
		t.Fatalf("pool rebind calls = %d", count)
	}
}

func TestStatusReportsTaskQueueNameAndPoolDrift(t *testing.T) {
	f := taskQueueComposeFile()
	fc := newTaskQueueComposeCaller()
	fc.agents["dev"] = map[string]any{"name": "dev", "state": "running", "image": "basic:latest"}
	fc.queues["DEV"] = taskproto.Queue{Prefix: "DEV", Name: "Old name", Revision: 1}
	fc.pools["DEV"] = map[string]taskproto.AgentPool{"developers": {Queue: "DEV", Name: "developers", Agents: []string{"other"}, Revision: 1}}
	var out strings.Builder
	r := NewRunner(fc, "", &out)
	if err := r.Status(f); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); !strings.Contains(got, "name drift") || !strings.Contains(got, "pool developers drift") {
		t.Fatalf("status output:\n%s", got)
	}
}

func TestStatusReportsMissingTaskQueueWithoutFailing(t *testing.T) {
	f := taskQueueComposeFile()
	fc := newTaskQueueComposeCaller()
	fc.agents["dev"] = map[string]any{"name": "dev", "state": "running", "image": "basic:latest"}
	var out strings.Builder
	r := NewRunner(fc, "", &out)
	if err := r.Status(f); err != nil {
		t.Fatalf("Status: %v", err)
	}
	if got := out.String(); !strings.Contains(got, "task queue DEV") || !strings.Contains(got, "MISSING") {
		t.Fatalf("status output:\n%s", got)
	}
}

func countCallsSince(calls []string, start int, want string) int {
	n := 0
	for _, call := range calls[start:] {
		if call == want {
			n++
		}
	}
	return n
}

func TestComposeIdempotencyHashesStructuredInputsWithoutDelimiterCollisions(t *testing.T) {
	left := composeIdempotency("pool", "a:b", "c")
	right := composeIdempotency("pool", "a", "b:c")
	if left == right {
		t.Fatalf("structured inputs collided: %q", left)
	}
	if left != composeIdempotency("pool", "a:b", "c") {
		t.Fatal("idempotency hash is not deterministic")
	}
}

// TestUpForwardsHarnessToCreate pins that a per-agent harness block is applied
// as launch-time overrides on the create body — including interactive, which
// the create endpoint accepts and compose must not silently drop.
func TestUpForwardsHarnessToCreate(t *testing.T) {
	const y = `
version: 1
agents:
  a:
    image: img:latest
    harness:
      type: claude
      model: claude-opus-4-8
      effort: high
      interactive: true
`
	fc := newFake()
	r := NewRunner(fc, "", io.Discard)
	f, _ := Parse([]byte(y))
	upNoBuild(t, r, f)
	body, ok := bodyFor(fc, "POST /api/agents").(map[string]any)
	if !ok {
		t.Fatalf("create body not a map: %#v", bodyFor(fc, "POST /api/agents"))
	}
	if body["harness"] != "claude" || body["model"] != "claude-opus-4-8" || body["effort"] != "high" {
		t.Fatalf("harness/model/effort not forwarded: %#v", body)
	}
	if body["interactive"] != true {
		t.Fatalf("interactive not forwarded: %#v", body)
	}
}

// Catches compose relying on the create endpoint's interactive default:
// agents without harness.interactive: true stay non-interactive.
func TestUpSendsExplicitNonInteractive(t *testing.T) {
	const y = `
version: 1
agents:
  a:
    image: img:latest
`
	fc := newFake()
	r := NewRunner(fc, "", io.Discard)
	f, _ := Parse([]byte(y))
	upNoBuild(t, r, f)
	body, ok := bodyFor(fc, "POST /api/agents").(map[string]any)
	if !ok || body["interactive"] != false {
		t.Fatalf("interactive not explicitly false: %#v", bodyFor(fc, "POST /api/agents"))
	}
}

func TestUpCreatesAndConvergesGoalSettings(t *testing.T) {
	off := false
	f := File{Version: 1, Agents: map[string]AgentSpec{
		"worker": {Image: "basic:latest", Goal: &GoalSpec{Enabled: &off, WaitCustomerTimeout: "2m", DeliveryCooldown: "1m"}},
	}}
	fc := newFake()
	r := NewRunner(fc, "", io.Discard)
	upNoBuild(t, r, f)
	create := bodyFor(fc, "POST /api/agents").(map[string]any)
	if create["goal_enabled"] != false || create["goal_wait_customer_timeout_s"] != 120 || create["goal_delivery_cooldown_s"] != 60 {
		t.Fatalf("create body = %#v", create)
	}

	fc.calls, fc.bodies = nil, nil
	on := true
	f.Agents["worker"] = AgentSpec{Image: "basic:latest", Goal: &GoalSpec{Enabled: &on, WaitCustomerTimeout: "3m", DeliveryCooldown: "2m"}}
	upNoBuild(t, r, f)
	if got := bodyFor(fc, "POST /api/agents/worker/goal-enabled"); !reflect.DeepEqual(got, map[string]any{"enabled": true}) {
		t.Fatalf("goal-enabled body = %#v", got)
	}
	if got := bodyFor(fc, "POST /api/agents/worker/goal-wait-customer-timeout"); !reflect.DeepEqual(got, map[string]any{"seconds": 180}) {
		t.Fatalf("goal timeout body = %#v", got)
	}
	if got := bodyFor(fc, "POST /api/agents/worker/goal-delivery-cooldown"); !reflect.DeepEqual(got, map[string]any{"seconds": 120}) {
		t.Fatalf("goal cooldown body = %#v", got)
	}
}

func TestUpOmittedGoalSettingsPreserveCurrentValues(t *testing.T) {
	fc := newFake()
	fc.agents["worker"] = map[string]any{
		"name": "worker", "state": "running", "image": "basic:latest", "group": "", "cwd": "",
		"goal_enabled": false, "goal_wait_customer_timeout_s": 17, "current_goal_task_key": "TARI-43",
	}
	r := NewRunner(fc, "", io.Discard)
	upNoBuild(t, r, File{Version: 1, Agents: map[string]AgentSpec{"worker": {Image: "basic:latest"}}})
	for _, call := range fc.calls {
		if strings.Contains(call, "/goal-") {
			t.Fatalf("omitted Goal field mutated daemon state: %v", fc.calls)
		}
	}
	if fc.agents["worker"]["goal_enabled"] != false || fc.agents["worker"]["goal_wait_customer_timeout_s"] != 17 || fc.agents["worker"]["current_goal_task_key"] != "TARI-43" {
		t.Fatalf("Goal state changed: %#v", fc.agents["worker"])
	}
}

func TestUpCreatesAndIsIdempotent(t *testing.T) {
	fc := newFake()
	r := NewRunner(fc, "", io.Discard)
	f, _ := Parse([]byte(goodYAML))
	// Reference an already-built image so no local build is attempted.
	upNoBuild(t, r, f)
	if len(fc.agents) != 2 || fc.groups["research-team"] == nil {
		t.Fatalf("first up did not create everything: agents=%v groups=%v", fc.agents, fc.groups)
	}
	if countCalls(fc, "POST /api/agents") != 2 {
		t.Fatalf("expected 2 agent creates, got %d", countCalls(fc, "POST /api/agents"))
	}
	// Second up on an already-converged file: ZERO mutating daemon calls.
	// The reconcile is truly idempotent — no agent creates, and (post diff-first
	// fix) no group or budget POSTs either.
	fc.calls = nil
	upNoBuild(t, r, f)
	if n := countCalls(fc, "POST /api/agents"); n != 0 {
		t.Fatalf("re-up created %d agents, want 0", n)
	}
	if n := countCalls(fc, "POST /api/groups"); n != 0 {
		t.Fatalf("re-up issued %d group POSTs, want 0 (already converged)", n)
	}
	if n := countCalls(fc, "POST /api/budgets"); n != 0 {
		t.Fatalf("re-up issued %d budget POSTs, want 0 (already converged)", n)
	}
}

// TestUpConvergesGroupLeadDrift proves the group skip is conditional: when a
// group already exists but its live lead differs from desired, the reconciler
// sets the lead with exactly one PATCH /api/groups/{name}/lead, after the lead
// joined the group, and creates no group.
func TestUpConvergesGroupLeadDrift(t *testing.T) {
	fc := newFake()
	// Pre-seed the group with a stale lead so only the lead needs converging.
	fc.groups["research-team"] = map[string]any{"name": "research-team", "lead": "someone-else"}
	r := NewRunner(fc, "", io.Discard)
	f, _ := Parse([]byte(goodYAML))
	upNoBuild(t, r, f)
	if n := countCalls(fc, "POST /api/groups"); n != 0 {
		t.Fatalf("lead drift caused %d group POSTs, want 0", n)
	}
	if n := countCalls(fc, "PATCH /api/groups/research-team/lead"); n != 1 {
		t.Fatalf("lead drift caused %d lead PATCHes, want exactly 1", n)
	}
	if got := fmt.Sprint(fc.groups["research-team"]["lead"]); got != "scout" {
		t.Fatalf("lead did not converge: lead=%q, want scout", got)
	}
}

// TestUpConvergesBudgetDrift proves the budget skip is conditional: when a
// budget with the same scope exists but a field (here limit) differs, the
// reconciler must issue exactly one POST /api/budgets for that scope.
func TestUpConvergesBudgetDrift(t *testing.T) {
	fc := newFake()
	r := NewRunner(fc, "", io.Discard)
	f, _ := Parse([]byte(goodYAML))
	// Converge once so all state exists.
	upNoBuild(t, r, f)
	// Drift the group budget's limit (desired 50) and re-up.
	fc.budgets["group:research-team"]["limit_usd"] = 999.0
	fc.calls = nil
	upNoBuild(t, r, f)
	if n := countCalls(fc, "POST /api/budgets"); n != 1 {
		t.Fatalf("limit drift caused %d budget POSTs, want exactly 1", n)
	}
	if got := fc.budgets["group:research-team"]["limit_usd"].(float64); got != 50 {
		t.Fatalf("budget limit did not converge: limit_usd=%v, want 50", got)
	}
}

func TestUpAppliesBudgets(t *testing.T) {
	fc := newFake()
	r := NewRunner(fc, "", io.Discard)
	f, _ := Parse([]byte(goodYAML))
	upNoBuild(t, r, f)
	// group + per-agent budgets => 2 budget.set calls.
	if n := countCalls(fc, "POST /api/budgets"); n != 2 {
		t.Fatalf("budget.set calls = %d, want 2 (%v)", n, fc.calls)
	}
}

// TestUpConvergesModelWithoutRecreating pins that an existing agent whose
// group, image and harness already match gets no create and no re-assign;
// its model converges in place with agent.model.
func TestUpConvergesModelWithoutRecreating(t *testing.T) {
	fc := newFake()
	fc.agents["scout"] = map[string]any{"name": "scout", "state": "running", "group": "research-team", "image": "analyst:latest", "harness": "claude", "model": "claude-sonnet"}
	fc.agents["writer"] = map[string]any{"name": "writer", "state": "running", "group": "research-team", "image": "analyst:latest", "harness": "claude"}
	fc.groups["research-team"] = map[string]any{"name": "research-team", "lead": "scout"}
	r := NewRunner(fc, "", io.Discard)
	f, _ := Parse([]byte(goodYAML))
	upNoBuild(t, r, f)
	if n := countCalls(fc, "POST /api/agents"); n != 0 {
		t.Fatalf("drift caused %d agent creates, want 0", n)
	}
	if n := countCalls(fc, "POST /api/agents/scout/harness"); n != 0 {
		t.Fatalf("converged harness was set again: %v", fc.calls)
	}
	if n := countCalls(fc, "POST /api/groups/research-team/assign"); n != 0 {
		t.Fatalf("group already converged but reconciler issued %d assign calls", n)
	}
	if got := fmt.Sprint(fc.agents["scout"]["model"]); got != "claude-opus-4-8" || countCalls(fc, "POST /api/agents/scout/model") != 1 {
		t.Fatalf("model did not converge with one call: model=%q %v", got, fc.calls)
	}
}

// TestUpAppliesAndConvergesCwd covers the three cwd paths: create sends the
// resolved cwd; an existing agent whose live cwd drifts gets a converge POST;
// an already-converged agent gets none.
func TestUpAppliesAndConvergesCwd(t *testing.T) {
	dir := t.TempDir()
	f := File{Version: 1, Agents: map[string]AgentSpec{
		"a": {Image: "img:latest", Cwd: "$CWD"},
	}}

	// create: body carries the resolved cwd (= compose dir).
	fc := newFake()
	r := NewRunner(fc, dir, io.Discard)
	upNoBuild(t, r, f)
	body, _ := bodyFor(fc, "POST /api/agents").(map[string]any)
	if body == nil || fmt.Sprint(body["cwd"]) != dir {
		t.Fatalf("create body cwd = %v, want %s", body, dir)
	}

	// converge: existing agent with drifting cwd -> exactly one POST .../cwd.
	fc2 := newFake()
	fc2.agents["a"] = map[string]any{"name": "a", "image": "img:latest", "cwd": "/old"}
	r2 := NewRunner(fc2, dir, io.Discard)
	upNoBuild(t, r2, f)
	if n := countCalls(fc2, "POST /api/agents/a/cwd"); n != 1 {
		t.Fatalf("cwd convergence POSTs = %d, want 1", n)
	}
	if got := fmt.Sprint(fc2.agents["a"]["cwd"]); got != dir {
		t.Fatalf("cwd did not converge: %q want %s", got, dir)
	}

	// converged: no cwd call when live already matches.
	fc3 := newFake()
	fc3.agents["a"] = map[string]any{"name": "a", "image": "img:latest", "cwd": dir}
	r3 := NewRunner(fc3, dir, io.Discard)
	upNoBuild(t, r3, f)
	if n := countCalls(fc3, "POST /api/agents/a/cwd"); n != 0 {
		t.Fatalf("converged cwd caused %d POSTs, want 0", n)
	}
}

// TestUpAppliesAndConvergesTimeout covers the three timeout paths: create sends
// the parsed seconds via /loop/timeout; an existing agent whose live timeout_s
// drifts gets a converge POST; an already-converged agent gets none. An agent
// that omits timeout gets no timeout call at all.
func TestUpAppliesAndConvergesTimeout(t *testing.T) {
	f := File{Version: 1, Agents: map[string]AgentSpec{
		"a": {Image: "img:latest", Timeout: "60m"},
	}}

	// create: a fresh agent gets the parsed seconds (60m = 3600s).
	fc := newFake()
	r := NewRunner(fc, "", io.Discard)
	upNoBuild(t, r, f)
	body, _ := bodyFor(fc, "POST /api/agents/a/loop/timeout").(map[string]any)
	if body == nil || fmt.Sprint(body["value"]) != "3600" {
		t.Fatalf("create timeout value = %v, want 3600", body)
	}

	// converge: existing agent with drifting timeout_s -> exactly one POST.
	fc2 := newFake()
	fc2.agents["a"] = map[string]any{"name": "a", "image": "img:latest", "timeout_s": float64(10)}
	r2 := NewRunner(fc2, "", io.Discard)
	upNoBuild(t, r2, f)
	if n := countCalls(fc2, "POST /api/agents/a/loop/timeout"); n != 1 {
		t.Fatalf("timeout convergence POSTs = %d, want 1", n)
	}
	if got := fmt.Sprint(fc2.agents["a"]["timeout_s"]); got != "3600" {
		t.Fatalf("timeout did not converge: %q want 3600", got)
	}

	// converged: no timeout call when live already matches.
	fc3 := newFake()
	fc3.agents["a"] = map[string]any{"name": "a", "image": "img:latest", "timeout_s": float64(3600)}
	r3 := NewRunner(fc3, "", io.Discard)
	upNoBuild(t, r3, f)
	if n := countCalls(fc3, "POST /api/agents/a/loop/timeout"); n != 0 {
		t.Fatalf("converged timeout caused %d POSTs, want 0", n)
	}

	// omitted: an agent without timeout makes no timeout call.
	fOmit := File{Version: 1, Agents: map[string]AgentSpec{"b": {Image: "img:latest"}}}
	fc4 := newFake()
	r4 := NewRunner(fc4, "", io.Discard)
	upNoBuild(t, r4, fOmit)
	if n := countCalls(fc4, "POST /api/agents/b/loop/timeout"); n != 0 {
		t.Fatalf("omitted timeout caused %d POSTs, want 0", n)
	}
}

// TestUpDefaultsCwdToComposeDir: an agent that omits cwd still runs in the
// compose file's directory (the project), both on create and on convergence.
func TestUpDefaultsCwdToComposeDir(t *testing.T) {
	dir := t.TempDir()
	f := File{Version: 1, Agents: map[string]AgentSpec{
		"a": {Image: "img:latest"}, // no Cwd
	}}

	// create: body carries the default cwd (= compose dir).
	fc := newFake()
	r := NewRunner(fc, dir, io.Discard)
	upNoBuild(t, r, f)
	body, _ := bodyFor(fc, "POST /api/agents").(map[string]any)
	if body == nil || fmt.Sprint(body["cwd"]) != dir {
		t.Fatalf("create body cwd = %v, want %s", body, dir)
	}

	// converge: existing agent whose live cwd differs gets a converge POST.
	fc2 := newFake()
	fc2.agents["a"] = map[string]any{"name": "a", "image": "img:latest", "cwd": "/old"}
	r2 := NewRunner(fc2, dir, io.Discard)
	upNoBuild(t, r2, f)
	if n := countCalls(fc2, "POST /api/agents/a/cwd"); n != 1 {
		t.Fatalf("default-cwd convergence POSTs = %d, want 1", n)
	}
	if got := fmt.Sprint(fc2.agents["a"]["cwd"]); got != dir {
		t.Fatalf("cwd did not converge to compose dir: %q want %s", got, dir)
	}
}

func TestUpConvergesLoopOnCreate(t *testing.T) {
	fc := newFake()
	f := File{Version: 1, Agents: map[string]AgentSpec{
		"a": {Image: "i:latest", Loop: &LoopSpec{Interval: "5m", Timeout: "60m", OnTimeout: "restart", OnError: "stop"}},
	}}
	r := &Runner{call: fc, out: io.Discard, skipBuild: true}
	if err := r.Up(f); err != nil {
		t.Fatal(err)
	}
	if b, _ := bodyFor(fc, "POST /api/agents/a/loop/interval").(map[string]any); b == nil || fmt.Sprint(b["value"]) != "300" {
		t.Errorf("interval not set to 300: %v", b)
	}
	if b, _ := bodyFor(fc, "POST /api/agents/a/loop/on-timeout").(map[string]any); b == nil || b["value"] != "restart" {
		t.Errorf("on-timeout not set to restart: %v", b)
	}
	if b, _ := bodyFor(fc, "POST /api/agents/a/loop/on-error").(map[string]any); b == nil || b["value"] != "stop" {
		t.Errorf("on-error not set to stop: %v", b)
	}
	if b, _ := bodyFor(fc, "POST /api/agents/a/loop/timeout").(map[string]any); b == nil || fmt.Sprint(b["value"]) != "3600" {
		t.Errorf("timeout not set to 3600 (loop.timeout wins): %v", b)
	}
}

func TestUpCreatesWithLoopDisabled(t *testing.T) {
	fc := newFake()
	off := false
	f := File{Version: 1, Agents: map[string]AgentSpec{"a": {Image: "i:latest", Loop: &LoopSpec{Enabled: &off}}}}
	r := &Runner{call: fc, out: io.Discard, skipBuild: true}
	if err := r.Up(f); err != nil {
		t.Fatal(err)
	}
	b := bodyFor(fc, "POST /api/agents").(map[string]any)
	if _, ok := b["loop"]; ok {
		t.Errorf("create body sends removed loop field: %v", b)
	}
	if got := fc.agents["a"]["enabled"]; got != false {
		t.Errorf("enabled after up = %v, want false", got)
	}
}

// TestUpStartsFreshCreateWhenEnabled is the C1 regression guard: since agents
// are now created disabled by default, a fresh `compose up` (agent not yet
// live) must explicitly POST /api/agents/{name}/start when the spec's loop is
// enabled — otherwise every newly created agent would sit stopped forever.
func TestUpStartsFreshCreateWhenEnabled(t *testing.T) {
	fc := newFake()
	f := File{Version: 1, Agents: map[string]AgentSpec{"a": {Image: "i:latest"}}}
	r := &Runner{call: fc, out: io.Discard, skipBuild: true}
	if err := r.Up(f); err != nil {
		t.Fatal(err)
	}
	if n := countCalls(fc, "POST /api/agents/a/start"); n != 1 {
		t.Fatalf("fresh enabled create issued %d start calls, want exactly 1 (%v)", n, fc.calls)
	}
}

// TestUpDoesNotStartFreshCreateWhenLoopDisabled is the C1 counterpart: a fresh
// create whose spec sets loop.enabled:false must stay stopped — no start call.
func TestUpDoesNotStartFreshCreateWhenLoopDisabled(t *testing.T) {
	fc := newFake()
	off := false
	f := File{Version: 1, Agents: map[string]AgentSpec{"a": {Image: "i:latest", Loop: &LoopSpec{Enabled: &off}}}}
	r := &Runner{call: fc, out: io.Discard, skipBuild: true}
	if err := r.Up(f); err != nil {
		t.Fatal(err)
	}
	if n := countCalls(fc, "POST /api/agents/a/start"); n != 0 {
		t.Fatalf("loop.enabled:false create issued %d start calls, want 0 (%v)", n, fc.calls)
	}
}

// TestUpReprovisionLoopStateMatchesCreate is the gaa.7 regression guard: a
// stopped agent re-provisioned by `up` must end in the SAME loop-enabled state
// a first-ever create would produce for the same file. Reprovision blanket-
// forces enabled=true (to honour the standalone /reprovision restart
// contract), so unless compose Up re-reads the post-reprovision row the converge
// step would diff the file against the stale pre-reprovision row (enabled
// =false, as a preserving `down` leaves it) and, for loop.enabled:false, see no
// drift and leave the loop wrongly running. Each case starts from a stopped,
// loop-disabled row and asserts the final live loop-enabled state after `up`
// equals what create produces (no block -> enabled by create default; enabled
// :false -> disabled; enabled:true -> enabled).
func TestUpReprovisionLoopStateMatchesCreate(t *testing.T) {
	on, off := true, false
	cases := []struct {
		name string
		loop *LoopSpec
		want bool // final enabled after up, == first-ever create for this file
	}{
		{"no-loop-block", nil, true},                       // create defaults loop:true
		{"enabled-false", &LoopSpec{Enabled: &off}, false}, // the bug this fixes
		{"enabled-true", &LoopSpec{Enabled: &on}, true},    // image-swap-restart guard
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fc := newFake()
			fc.agents["a"] = map[string]any{"name": "a", "state": "stopped", "image_removed": true,
				"image": "i:latest", "group": "", "cwd": "", "enabled": false}
			f := File{Version: 1, Agents: map[string]AgentSpec{
				"a": {Image: "i:latest", Loop: tc.loop},
			}}
			r := &Runner{call: fc, out: io.Discard, skipBuild: true}
			if err := r.Up(f); err != nil {
				t.Fatal(err)
			}
			if countCalls(fc, "POST /api/agents/a/reprovision") != 1 {
				t.Fatalf("agent was not reprovisioned exactly once: %v", fc.calls)
			}
			if countCalls(fc, "POST /api/agents") != 0 {
				t.Fatalf("stopped agent was recreated instead of reprovisioned: %v", fc.calls)
			}
			if got := fc.agents["a"]["enabled"]; got != tc.want {
				t.Fatalf("final enabled = %v, want %v (calls: %v)", got, tc.want, fc.calls)
			}
		})
	}
}

// TestUpKeepsStoppedAgentThatHasItsImage is the defect: up re-provisioned
// every stopped agent, also one that the file keeps stopped with
// loop.enabled:false. The re-provision turned its loop on, so a second up was
// not idempotent and the agent could start an iteration. Only an agent whose
// image tree compose down removed (image_removed) is re-provisioned.
func TestUpKeepsStoppedAgentThatHasItsImage(t *testing.T) {
	off := false
	fc := newFake()
	fc.agents["a"] = map[string]any{"name": "a", "state": "stopped",
		"image": "i:latest", "group": "", "cwd": "", "enabled": false}
	f := File{Version: 1, Agents: map[string]AgentSpec{
		"a": {Image: "i:latest", Loop: &LoopSpec{Enabled: &off}},
	}}
	var out bytes.Buffer
	r := &Runner{call: fc, out: &out, skipBuild: true}
	if err := r.Up(f); err != nil {
		t.Fatal(err)
	}
	for _, call := range []string{"POST /api/agents/a/reprovision", "POST /api/agents/a/start", "POST /api/agents/a/stop"} {
		if countCalls(fc, call) != 0 {
			t.Fatalf("up called %s on a stopped agent with its image: %v", call, fc.calls)
		}
	}
	if !strings.Contains(out.String(), "ok       agent:a") {
		t.Fatalf("agent a is not ok:\n%s", out.String())
	}
}

// A stopped agent that has its image and a file that enables its loop is
// started in the start phase, not re-provisioned.
func TestUpStartsStoppedAgentThatHasItsImage(t *testing.T) {
	fc := newFake()
	fc.agents["a"] = map[string]any{"name": "a", "state": "stopped",
		"image": "i:latest", "group": "", "cwd": "", "enabled": false}
	upNoBuild(t, NewRunner(fc, "", io.Discard), File{Version: 1, Agents: map[string]AgentSpec{"a": {Image: "i:latest"}}})
	if countCalls(fc, "POST /api/agents/a/reprovision") != 0 || countCalls(fc, "POST /api/agents/a/start") != 1 {
		t.Fatalf("want one start and no reprovision: %v", fc.calls)
	}
	if fc.agents["a"]["state"] != "running" {
		t.Fatalf("agent not running: %#v", fc.agents["a"])
	}
}

func TestUpConvergedLoopMakesNoCalls(t *testing.T) {
	fc := newFake()
	f := File{Version: 1, Agents: map[string]AgentSpec{
		"a": {Image: "i:latest", Loop: &LoopSpec{Interval: "5m", OnTimeout: "restart"}},
	}}
	r := &Runner{call: fc, out: io.Discard, skipBuild: true}
	if err := r.Up(f); err != nil { // create + set
		t.Fatal(err)
	}
	fc2 := &fakeCaller{agents: fc.agents, groups: fc.groups, budgets: fc.budgets} // reuse converged state
	r2 := &Runner{call: fc2, out: io.Discard, skipBuild: true}
	if err := r2.Up(f); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"/loop/interval", "/loop/on-timeout", "/loop/on-error"} {
		n := 0
		for _, c := range fc2.calls {
			if strings.HasSuffix(c, suffix) {
				n++
			}
		}
		if n != 0 {
			t.Errorf("converged file re-POSTed %s (%d times)", suffix, n)
		}
	}
}

func TestStatusReportsIntervalDrift(t *testing.T) {
	fc := newFake()
	fc.agents["a"] = map[string]any{"name": "a", "state": "running", "image": "i:latest",
		"group": "", "cwd": "", "interval_s": float64(120)}
	f := File{Version: 1, Agents: map[string]AgentSpec{
		"a": {Image: "i:latest", Loop: &LoopSpec{Interval: "5m"}},
	}}
	var buf strings.Builder
	r := &Runner{call: fc, out: &buf, skipBuild: true}
	if err := r.Status(f); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "interval drift") {
		t.Errorf("expected interval drift, got:\n%s", buf.String())
	}
}

// TestUpConvergesMaxIdle: loop.max_idle_iterations converges onto the agent both
// as a create-time endpoint call and as the persisted value.
func TestUpConvergesMaxIdle(t *testing.T) {
	fc := newFake()
	three := 3
	f := File{Version: 1, Agents: map[string]AgentSpec{
		"a": {Image: "i:latest", Loop: &LoopSpec{MaxIdleIterations: &three}},
	}}
	r := NewRunner(fc, "", io.Discard)
	upNoBuild(t, r, f)
	if b, _ := bodyFor(fc, "POST /api/agents/a/loop/max-idle").(map[string]any); b == nil || fmt.Sprint(b["value"]) != "3" {
		t.Errorf("max-idle not set to 3: %v", b)
	}
	if got := fmt.Sprint(fc.agents["a"]["max_idle_iterations"]); got != "3" {
		t.Errorf("agent max_idle_iterations did not converge to 3: %q", got)
	}
}

// TestUpOmittedMaxIdleMakesNoCall: leaving max_idle_iterations unset never POSTs
// the loop/max-idle endpoint, so the daemon default (0, disabled) is untouched.
func TestUpOmittedMaxIdleMakesNoCall(t *testing.T) {
	fc := newFake()
	f := File{Version: 1, Agents: map[string]AgentSpec{
		"a": {Image: "i:latest", Loop: &LoopSpec{Interval: "5m"}},
	}}
	r := NewRunner(fc, "", io.Discard)
	upNoBuild(t, r, f)
	if n := countCalls(fc, "POST /api/agents/a/loop/max-idle"); n != 0 {
		t.Errorf("omitted max-idle caused %d POSTs, want 0", n)
	}
}

// TestUpReconvergesMaxIdleDrift: an existing agent whose live max_idle_iterations
// differs from the file gets exactly one converge POST; a converged value makes
// none.
func TestUpReconvergesMaxIdleDrift(t *testing.T) {
	five := 5
	f := File{Version: 1, Agents: map[string]AgentSpec{
		"a": {Image: "i:latest", Loop: &LoopSpec{MaxIdleIterations: &five}},
	}}

	// drift: live value 1 != want 5 -> one converge POST, value re-converged.
	fc := newFake()
	fc.agents["a"] = map[string]any{"name": "a", "image": "i:latest", "max_idle_iterations": float64(1)}
	r := NewRunner(fc, "", io.Discard)
	upNoBuild(t, r, f)
	if n := countCalls(fc, "POST /api/agents/a/loop/max-idle"); n != 1 {
		t.Fatalf("max-idle drift POSTs = %d, want 1", n)
	}
	if got := fmt.Sprint(fc.agents["a"]["max_idle_iterations"]); got != "5" {
		t.Fatalf("max_idle_iterations did not re-converge to 5: %q", got)
	}

	// converged: live already matches -> no POST.
	fc2 := newFake()
	fc2.agents["a"] = map[string]any{"name": "a", "image": "i:latest", "max_idle_iterations": float64(5)}
	r2 := NewRunner(fc2, "", io.Discard)
	upNoBuild(t, r2, f)
	if n := countCalls(fc2, "POST /api/agents/a/loop/max-idle"); n != 0 {
		t.Errorf("converged max-idle caused %d POSTs, want 0", n)
	}
}

// TestStatusReportsMaxIdleDrift: status surfaces a max_idle_iterations mismatch
// as drift without mutating the agent.
func TestStatusReportsMaxIdleDrift(t *testing.T) {
	fc := newFake()
	fc.agents["a"] = map[string]any{"name": "a", "state": "running", "image": "i:latest",
		"group": "", "cwd": "", "max_idle_iterations": float64(1)}
	three := 3
	f := File{Version: 1, Agents: map[string]AgentSpec{
		"a": {Image: "i:latest", Loop: &LoopSpec{MaxIdleIterations: &three}},
	}}
	var buf strings.Builder
	r := NewRunner(fc, "", &buf)
	if err := r.Status(f); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "max_idle_iterations drift") {
		t.Errorf("expected max_idle_iterations drift, got:\n%s", buf.String())
	}
}

// TestComposeRejectsSubscribe: subscriptions are gone with the channel bus, so
// a subscribe: key on an agent is an unknown field.
func TestComposeRejectsSubscribe(t *testing.T) {
	const y = `
version: 1
agents:
  a:
    image: img:latest
    subscribe:
      - group:dev:broadcast
`
	if _, err := Parse([]byte(y)); err == nil || !strings.Contains(err.Error(), "subscribe") {
		t.Fatalf("parse = %v; want an unknown field error naming subscribe", err)
	}
}

func TestComposeWithoutGroups(t *testing.T) {
	t.Parallel()
	fc := newFake()
	outage := &client.APIError{Code: "module_unavailable", Msg: "groups unavailable"}
	fc.fail = map[string]error{"GET /api/groups": outage}
	r := NewRunner(fc, "", io.Discard)
	f := File{Version: 1, Agents: map[string]AgentSpec{"a": {Image: "i"}}}
	if err := r.Up(f); err != nil {
		t.Fatal(err)
	}
	fc.calls = nil
	f.Groups = map[string]GroupSpec{"red": {}}
	if err := r.Up(f); err != outage {
		t.Fatalf("up: %v", err)
	}
	if err := r.Down(f, true); err != outage {
		t.Fatalf("down: %v", err)
	}
	for _, call := range fc.calls {
		if !strings.HasPrefix(call, "GET ") {
			t.Fatalf("mutated before check: %v", fc.calls)
		}
	}
	f.Groups = nil
	if err := r.Down(f, true); err != nil {
		t.Fatal(err)
	}
}

func TestComposeAssignmentBeforeLaunch(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		state         string
		kept, enabled bool
	}{{"stopped", true, false}, {"running", false, true}, {"running", false, false}} {
		fc := newFake()
		fc.agents["a"] = map[string]any{"name": "a", "state": tc.state, "image_removed": tc.kept, "enabled": tc.enabled, "image": "i:latest", "harness": "claude"}
		fc.fail = map[string]error{"POST /api/groups/red/assign": fmt.Errorf("assignment failed")}
		f := File{Version: 1, Groups: map[string]GroupSpec{"red": {}}, Agents: map[string]AgentSpec{"a": {Image: "i", Group: "red", Harness: &HarnessSpec{Type: "codex"}, Loop: &LoopSpec{Enabled: new(true)}}}}
		if err := NewRunner(fc, "", io.Discard).Up(f); err == nil || countCalls(fc, "POST /api/groups/red/assign") != 1 {
			t.Fatalf("assignment: %v %v", err, fc.calls)
		}
		for _, verb := range []string{"stop", "start", "reprovision"} {
			if countCalls(fc, "POST /api/agents/a/"+verb) != 0 {
				t.Errorf("launch crossed failed assignment: %v", fc.calls)
			}
		}
	}
}

func TestDownReportsPendingGroupCleanup(t *testing.T) {
	t.Parallel()
	fc := newFake()
	fc.groups["red"] = map[string]any{"name": "red"}
	const remove = "DELETE /api/groups/red"
	fc.fail = map[string]error{remove: &client.APIError{Code: "volume_cleanup_failed"}}
	r := NewRunner(fc, "", io.Discard)
	f := File{Version: 1, Groups: map[string]GroupSpec{"red": {}}}
	if err := r.Down(f, true); !isAPIError(err, "volume_cleanup_failed") || !strings.Contains(err.Error(), "group rm red --volumes") {
		t.Fatalf("cleanup: %v %v", err, fc.calls)
	}
}
