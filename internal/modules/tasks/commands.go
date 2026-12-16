package tasksmodule

import (
	"context"
	"strings"

	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/modules/tasks/taskwire"
	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// The task operator commands are the only copy: the daemon serves them
// from this module through the gateway, and ttasks builds its operator CLI
// from them. The OpenAPI snapshot (internal/core/commands/testdata/openapi.json)
// pins their routes, arguments and result types, the ttasks golden
// (internal/modules/tasks/taskcli/testdata/operator-tree.json) their command line, and
// manifest_test.go and manifest_cli_test.go their groups, CLIHidden and body
// bounds.

// commands returns the task operator commands.
func (m *Module) commands() []modkit.Command {
	return []modkit.Command{
		m.taskActivity(),
		m.taskRoute("tasks.queue.list", "GET", "/api/task-queues", "List task queues",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				queues, err := control.ListQueues(ctx, actor)
				return TaskQueueList{Queues: queues, Count: len(queues)}, err
			}),
		m.taskRoute("tasks.queue.create", "POST", "/api/task-queues", "Create a task queue",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				return control.CreateQueue(ctx, actor, tasks.CreateQueueInput{
					Prefix:           p.Trimmed("prefix"),
					Name:             p.Trimmed("name"),
					Description:      p.Trimmed("description"),
					Owners:           p.Strings("owners"),
					ResponsibleAgent: p.Trimmed("responsible_agent"),
				})
			}),
		m.taskRoute("tasks.queue.get", "GET", "/api/task-queues/{prefix}", "Inspect a task queue",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				return control.GetQueue(ctx, actor, p.Trimmed("prefix"))
			}),
		m.taskRoute("tasks.queue.update", "PATCH", "/api/task-queues/{prefix}", "Update a task queue",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				var owners *[]string
				if p.Has("owners") {
					value := p.Strings("owners")
					owners = &value
				}
				return control.UpdateQueue(ctx, actor, p.Trimmed("prefix"), tasks.UpdateQueueInput{
					Name:             p.OptString("name"),
					Description:      p.OptString("description"),
					Owners:           owners,
					ResponsibleAgent: p.OptString("responsible_agent"),
					Revision:         p.Int64("revision"),
				})
			}),
		m.taskRoute("tasks.list", "GET", "/api/tasks", "List native tasks",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				var in taskwire.ListRequest
				taskwire.Decode(p, &in)
				return control.ListTasks(ctx, actor, tasks.ListFilterFromRequest(&in))
			}),
		m.taskRoute("tasks.create", "POST", "/api/tasks", "Create a native task",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				var in taskwire.CreateRequest
				taskwire.Decode(p, &in)
				return control.CreateTask(ctx, actor, tasks.CreateInputFromRequest(&in))
			}),
		m.taskRoute("tasks.get", "GET", "/api/tasks/{key}", "Inspect a native task",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				return control.GetTask(ctx, actor, p.Trimmed("key"))
			}),
		m.taskRoute("tasks.update", "PATCH", "/api/tasks/{key}", "Update a native task",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				var in taskwire.UpdateRequest
				taskwire.Decode(p, &in)
				return control.UpdateTask(ctx, actor, in.Key, tasks.UpdateInputFromRequest(&in))
			}),
		m.taskRoute("tasks.export", "GET", "/api/tasks/{key}/export", "Export a task tree for transfer to another daemon",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				return control.ExportTask(ctx, actor, p.Trimmed("key"))
			}),
		m.taskRoute("tasks.import", "POST", "/api/tasks/import", "Import a task tree exported from another daemon",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				var bundle tasks.TransferBundle
				if err := p.Decode("bundle", &bundle); err != nil {
					return nil, modkit.Error{Code: "invalid_request", Msg: "bundle has an invalid schema"}
				}
				return control.ImportTask(ctx, actor, bundle)
			}),
		m.taskRoute("tasks.claim", "POST", "/api/tasks/{key}/claim", "Claim a native task",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				return control.ClaimTask(ctx, actor, p.Trimmed("key"), p.Int64("revision"))
			}),
		m.taskRoute("tasks.move", "POST", "/api/tasks/{key}/move", "Move a task in the task tree",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				var in taskwire.MoveRequest
				taskwire.Decode(p, &in)
				return control.MoveTask(ctx, actor, in.Key, tasks.MoveInputFromRequest(&in))
			}),
		m.taskRoute("tasks.complete", "POST", "/api/tasks/{key}/complete", "Complete a task",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				var in taskwire.DoneRequest
				taskwire.Decode(p, &in)
				return control.CompleteTask(ctx, actor, in.Key, tasks.DoneInputFromRequest(&in))
			}),
		m.taskRoute("tasks.comments.list", "GET", "/api/tasks/{key}/comments", "List task comments",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				detail, err := control.GetTask(ctx, actor, p.Trimmed("key"))
				return TaskCommentList{Comments: detail.Comments, Count: len(detail.Comments)}, err
			}),
		m.taskRoute("tasks.comments.add", "POST", "/api/tasks/{key}/comments", "Add a task comment",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				var in taskwire.CommentRequest
				taskwire.Decode(p, &in)
				return control.AddComment(ctx, actor, in.Key, tasks.CommentInputFromRequest(&in))
			}),
		m.taskRoute("tasks.waits.dismiss", "POST", "/api/tasks/{key}/waits/dismiss", "Dismiss the customer's open questions on a task without an answer",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				return control.DismissWaits(ctx, actor, p.Trimmed("key"))
			}),
		m.taskRoute("tasks.relations.list", "GET", "/api/tasks/{key}/relations", "List task relations",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				detail, err := control.GetTask(ctx, actor, p.Trimmed("key"))
				return TaskRelationList{Relations: detail.Relations, Count: len(detail.Relations)}, err
			}),
		m.taskRoute("tasks.relations.add", "POST", "/api/tasks/{key}/relations", "Add a task relation",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				var in taskwire.RelateRequest
				taskwire.Decode(p, &in)
				return control.AddRelation(ctx, actor, in.Key, tasks.RelateInputFromRequest(&in))
			}),
		m.taskRoute("tasks.relations.delete", "DELETE", "/api/tasks/{key}/relations", "Delete a task relation",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				in := tasks.DeleteRelationInput{
					RelationID: p.Int64("relation_id"), Revision: p.Int64("revision"),
					IdempotencyKey: p.Trimmed("idempotency_key"),
				}
				if err := control.DeleteRelation(ctx, actor, p.Trimmed("key"), in); err != nil {
					return nil, err
				}
				return TaskRelationDeleted{Deleted: true, RelationID: in.RelationID}, nil
			}),
		m.taskRoute("tasks.events", "GET", "/api/tasks/{key}/events", "List task events",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				events, err := control.ListEvents(ctx, actor, p.Trimmed("key"),
					p.Int64("after"), int(p.Int64("limit")))
				return TaskEventList{Events: events, Count: len(events)}, err
			}),
		m.taskRoute("tasks.principals", "GET", "/api/task-principals", "List task principals",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				return control.Principals(ctx, actor)
			}),
		m.taskRoute("tasks.queue.pool.set", "PATCH", "/api/task-queues/{queue}/pools/{pool}", "Bind agents to a logical workflow pool",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				return control.RebindAgentPool(ctx, actor, p.Trimmed("queue"), p.Trimmed("pool"), p.Strings("agents"), p.Int64("revision"), p.Trimmed("idempotency_key"))
			}),
		m.taskRoute("tasks.queue.pool.delete", "DELETE", "/api/task-queues/{queue}/pools/{pool}", "Delete a logical workflow pool the queue no longer uses",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				deleted, err := control.DeleteAgentPool(ctx, actor, p.Trimmed("queue"), p.Trimmed("pool"), p.Int64("revision"), p.Trimmed("idempotency_key"))
				return TaskAgentPoolDeleted(deleted), err
			}),
		m.taskRoute("tasks.queue.pool.list", "GET", "/api/task-queues/{queue}/pools", "List logical workflow pools",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				items, err := control.ListAgentPools(ctx, actor, p.Trimmed("queue"))
				return TaskAgentPoolList{Items: items, Count: len(items)}, err
			}),
		m.taskRoute("tasks.queue.pool.get", "GET", "/api/task-queues/{queue}/pools/{pool}", "Inspect a logical workflow pool",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				return control.GetAgentPool(ctx, actor, p.Trimmed("queue"), p.Trimmed("pool"))
			}),
		m.taskRoute("tasks.queue.trigger.list", "GET", "/api/task-queues/{queue}/workflow-triggers", "List queue workflow triggers",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				items, err := control.ListQueueWorkflowTriggers(ctx, actor, p.Trimmed("queue"))
				return TaskTriggerList{Items: items, Count: len(items)}, err
			}),
		m.taskRoute("tasks.queue.trigger.create", "POST", "/api/task-queues/{queue}/workflow-triggers", "Create a queue workflow trigger",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				return control.CreateQueueWorkflowTrigger(ctx, actor, p.Trimmed("queue"), tasks.CreateQueueWorkflowTriggerInput{Pattern: p.Trimmed("pattern"), CorrelationKey: p.Trimmed("correlation_key"), Action: p.Trimmed("action")})
			}),
		m.taskRoute("tasks.queue.trigger.delete", "DELETE", "/api/task-queues/{queue}/workflow-triggers/{id}", "Delete a queue workflow trigger",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				id := p.Int64("id")
				if err := control.DeleteQueueWorkflowTrigger(ctx, actor, p.Trimmed("queue"), id); err != nil {
					return nil, err
				}
				return TaskTriggerDeleted{Deleted: true, ID: id}, nil
			}),
		m.taskRoute("tasks.advance", "POST", "/api/tasks/{key}/advance", "Declare an outcome for a workflow task's current status",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				var in taskwire.AdvanceRequest
				taskwire.Decode(p, &in)
				return control.Advance(ctx, actor, in.Key, tasks.AdvanceInputFromRequest(&in))
			}),
		m.taskRoute("tasks.artifacts.set", "PUT", "/api/tasks/{key}/artifacts/{name}", "Set a workflow task artifact",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				var in taskwire.ArtifactSetRequest
				taskwire.Decode(p, &in)
				return control.SetArtifact(ctx, actor, in.Key, in.Name, in.Text())
			}),
		m.taskRoute("tasks.artifacts.list", "GET", "/api/tasks/{key}/artifacts", "List the current artifacts of a workflow task",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				artifacts, err := control.ListArtifacts(ctx, actor, p.Trimmed("key"))
				return TaskArtifactList{Artifacts: artifacts, Count: len(artifacts)}, err
			}),
		m.taskRoute("tasks.artifacts.get", "GET", "/api/tasks/{key}/artifacts/{name}", "Show a workflow task artifact and its history",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				artifact, history, err := control.GetArtifact(ctx, actor, p.Trimmed("key"), p.Trimmed("name"))
				return TaskArtifactHistory{Artifact: artifact, History: history}, err
			}),
		m.taskRoute("tasks.budget", "GET", "/api/tasks/{key}/budget", "Show the AI spending limit of a task and what its subtree spent",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				return control.TaskBudget(ctx, actor, p.Trimmed("key"))
			}),
		m.taskRoute("tasks.workflow.get", "GET", "/api/tasks/{key}/workflow", "Show where a workflow task is and what it may do next",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				return control.GetWorkflow(ctx, actor, p.Trimmed("key"))
			}),
		m.taskRoute("tasks.workflow.requests.get", "GET", "/api/tasks/{key}/workflow/requests/{id}", "Show one transition request of a workflow task",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				return control.GetTransitionRequest(ctx, actor, p.Trimmed("key"), p.Int64("id"))
			}),
		m.taskRoute("tasks.workflow.requests.retry", "POST", "/api/tasks/{key}/workflow/requests/{id}/retry", "Run the checks of a failed transition request again",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				return control.RetryTransitionRequest(ctx, actor, p.Trimmed("key"), p.Int64("id"))
			}),
		m.taskRoute("tasks.workflow.runs.list", "GET", "/api/tasks/{key}/workflow/runs", "List the script runs of a workflow task",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				runs, err := control.ListScriptRuns(ctx, actor, p.Trimmed("key"))
				return TaskScriptRunList{Runs: runs, Count: len(runs)}, err
			}),
		m.taskRoute("tasks.workflow.runs.get", "GET", "/api/tasks/{key}/workflow/runs/{id}", "Show one script run of a workflow task",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				return control.GetScriptRun(ctx, actor, p.Trimmed("key"), p.Int64("id"))
			}),
		m.taskRoute("tasks.workflow.runs.log", "GET", "/api/tasks/{key}/workflow/runs/{id}/log", "Read the tail of a script run's log",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				id := p.Int64("id")
				maxBytes, err := tasks.ParseMaxBytes(p["max_bytes"])
				if err != nil {
					return nil, err
				}
				text, truncated, err := control.ScriptRunLog(ctx, actor, p.Trimmed("key"), id, maxBytes)
				return TaskRunLog{RunID: id, Text: text, Truncated: truncated}, err
			}),
		m.taskRoute("tasks.workflow.move", "POST", "/api/tasks/{key}/workflow/move", "Move a workflow task to another status",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				var in taskwire.WorkflowMoveRequest
				taskwire.Decode(p, &in)
				return control.MoveWorkflow(ctx, actor, in.Key, in.To, in.Reason)
			}),
		m.taskRoute("tasks.workflow.upgrade", "POST", "/api/tasks/{key}/workflow/upgrade", "Restart a workflow task at the version its queue is bound to",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				var in taskwire.WorkflowUpgradeRequest
				taskwire.Decode(p, &in)
				return control.UpgradeWorkflow(ctx, actor, in.Key, in.Reason)
			}),
		m.taskRoute("tasks.workflow.resume", "POST", "/api/tasks/{key}/workflow/resume", "Resolve the pause of a workflow task",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				var in taskwire.ResumeRequest
				taskwire.Decode(p, &in)
				return control.ResumeWorkflow(ctx, actor, in.Key, in.Decision)
			}),
		m.taskRoute("tasks.workflow.watch", "POST", "/api/tasks/{key}/workflow/watch", "Run the watch script of a workflow task now",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				return control.RunWatchNow(ctx, actor, p.Trimmed("key"))
			}),
		m.taskRoute("tasks.workflow.reassign", "POST", "/api/tasks/{key}/workflow/reassign", "Hand the pool status of a workflow task to another member",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				var in taskwire.ReassignRequest
				taskwire.Decode(p, &in)
				return control.ReassignWorkflow(ctx, actor, in.Key, in.Agent)
			}),
		m.taskRoute("tasks.cancel", "POST", "/api/tasks/{key}/cancel", "Cancel a workflow task",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				return control.CancelWorkflowTask(ctx, actor, p.Trimmed("key"))
			}),
		m.taskRoute("tasks.requeue", "POST", "/api/tasks/{key}/requeue", "Move a task to another queue as a new task",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				var in taskwire.RequeueRequest
				taskwire.Decode(p, &in)
				return control.RequeueTask(ctx, actor, in.Key, tasks.RequeueInputFromRequest(&in))
			}),
		m.taskRoute("tasks.queue.workflow.set", "PUT", "/api/task-queues/{queue}/workflow", "Bind a workflow image to a queue",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				return control.SetQueueWorkflow(ctx, actor, p.Trimmed("queue"), p.Trimmed("ref"), p.Int64("revision"))
			}),
		m.taskRoute("tasks.queue.workflow.get", "GET", "/api/task-queues/{queue}/workflow", "Show the workflow image a queue is bound to",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				return control.GetQueueWorkflow(ctx, actor, p.Trimmed("queue"))
			}),
		m.taskRoute("tasks.queue.workflow.clear", "DELETE", "/api/task-queues/{queue}/workflow", "Unbind the workflow image from a queue",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				queue := p.Trimmed("queue")
				if err := control.ClearQueueWorkflow(ctx, actor, queue, p.Int64("revision")); err != nil {
					return nil, err
				}
				return TaskQueueWorkflowCleared{Queue: queue, Cleared: true}, nil
			}),
		withMaxBody(m.taskRoute("tasks.queue.secret.set", "PUT", "/api/task-queues/{queue}/secrets/{key}", "Set a queue secret for workflow scripts",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				queue, key := p.Trimmed("queue"), p.Trimmed("key")
				info, err := control.SetQueueSecretInfo(ctx, actor, queue, key, p.String("value"))
				if err != nil {
					return nil, err
				}
				return TaskQueueSecretSet{Queue: strings.ToUpper(queue), Key: key, UpdatedAt: info.UpdatedAt}, nil
			}), maxQueueSecretBody),
		m.taskRoute("tasks.queue.secret.ls", "GET", "/api/task-queues/{queue}/secrets", "List the keys of a queue's secrets and the required ones the global env holds",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				queue := p.Trimmed("queue")
				items, err := control.ListQueueSecrets(ctx, actor, queue)
				if err != nil {
					return nil, err
				}
				// Names only: a value of the global environment never leaves the daemon.
				global, err := control.QueueSecretsInGlobalEnv(ctx, actor, queue)
				return TaskQueueSecretList{Secrets: items, Count: len(items), GlobalEnv: global}, err
			}),
		m.taskRoute("tasks.queue.source.ls", "GET", "/api/task-queues/{queue}/sources", "List the workflow sources of a queue and their recent runs",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				items, err := control.ListQueueSources(ctx, actor, p.Trimmed("queue"))
				return TaskQueueSourceList{Sources: items, Count: len(items)}, err
			}),
		m.taskRoute("tasks.queue.source.log", "GET", "/api/task-queues/{queue}/source-runs/{id}/log", "Read the tail of a workflow source run's log",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				id := p.Int64("id")
				maxBytes, err := tasks.ParseMaxBytes(p["max_bytes"])
				if err != nil {
					return nil, err
				}
				text, truncated, err := control.QueueSourceRunLog(ctx, actor, p.Trimmed("queue"), id, maxBytes)
				return TaskRunLog{RunID: id, Text: text, Truncated: truncated}, err
			}),
		m.taskRoute("tasks.queue.secret.rm", "DELETE", "/api/task-queues/{queue}/secrets/{key}", "Remove a queue secret",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				queue, key := p.Trimmed("queue"), p.Trimmed("key")
				if err := control.RemoveQueueSecret(ctx, actor, queue, key); err != nil {
					return nil, err
				}
				return TaskQueueValueRemoved{Queue: strings.ToUpper(queue), Key: key, Removed: true}, nil
			}),
		withMaxBody(m.taskRoute("tasks.queue.env.set", "PUT", "/api/task-queues/{queue}/env/{key}", "Set a plain queue env var for workflow scripts",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				queue, key := p.Trimmed("queue"), p.Trimmed("key")
				item, err := control.SetQueueEnvInfo(ctx, actor, queue, key, p.String("value"))
				if err != nil {
					return nil, err
				}
				return TaskQueueEnvSet{Queue: strings.ToUpper(queue), Key: key, Value: item.Value, UpdatedAt: item.UpdatedAt}, nil
			}), maxQueueSecretBody),
		m.taskRoute("tasks.queue.env.ls", "GET", "/api/task-queues/{queue}/env", "List the plain env vars of a queue with their values",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				items, err := control.ListQueueEnv(ctx, actor, p.Trimmed("queue"))
				return TaskQueueEnvList{Env: items, Count: len(items)}, err
			}),
		m.taskRoute("tasks.queue.env.rm", "DELETE", "/api/task-queues/{queue}/env/{key}", "Remove a plain queue env var",
			func(ctx context.Context, control Control, actor tasks.Actor, p modkit.Params) (any, error) {
				queue, key := p.Trimmed("queue"), p.Trimmed("key")
				if err := control.RemoveQueueEnv(ctx, actor, queue, key); err != nil {
					return nil, err
				}
				return TaskQueueValueRemoved{Queue: strings.ToUpper(queue), Key: key, Removed: true}, nil
			}),
	}
}

// maxQueueSecretBody bounds the body of a queue secret PUT: a 64 KiB value
// with JSON escaping fits well within it.
const maxQueueSecretBody = 512 << 10

// withMaxBody sets the request body bound of an HTTP command.
func withMaxBody(cmd modkit.Command, limit int64) modkit.Command {
	route := *cmd.HTTP
	route.MaxBodyBytes = limit
	cmd.HTTP = &route
	return cmd
}

// taskHandler serves one task command with the service and the caller's actor.
type taskHandler func(context.Context, Control, tasks.Actor, modkit.Params) (any, error)

// taskRoute declares the task command at path with its arguments, derived
// from the route and the taskwire.Specs table, and its result type.
func (m *Module) taskRoute(path, method, route, summary string, handler taskHandler) modkit.Command {
	withResult, ok := taskResultTypes[path]
	if !ok {
		panic(path + ": no result type in taskResultTypes")
	}
	return withResult(modkit.Command{
		Command: modproto.Command{
			Path: path, Summary: summary, CLIHidden: true,
			Args: routeArgs(path, method, route),
			HTTP: &modproto.HTTPRoute{Method: method, Path: route},
		},
		Handler: m.serve(path, func(ctx context.Context, actor tasks.Actor, r modkit.Request) (any, error) {
			return handler(ctx, m.cfg.Control, actor, modkit.Params(r.Params))
		}),
	})
}

// serve wraps the handler of the command at path: it refuses a module without
// a Control and a call without a known principal, and maps the error.
func (m *Module) serve(path string, h func(context.Context, tasks.Actor, modkit.Request) (any, error)) func(context.Context, modkit.Request) (any, error) {
	return func(ctx context.Context, r modkit.Request) (any, error) {
		if m.cfg.Control == nil {
			return nil, errUnavailable
		}
		actor, err := actorOf(r.Principal)
		if err != nil {
			return nil, err
		}
		result, err := h(ctx, actor, r)
		if err != nil {
			return nil, m.answer(path, err)
		}
		return result, nil
	}
}

// routeArgs returns the arguments of a task route: its path parameters first,
// then the body arguments. An argument without a flag gets its name with
// dashes; one without a type is a string, which is what the daemon's
// registry reads an untyped argument as.
func routeArgs(path, method, route string) []modproto.Arg {
	bodyArgs := taskWireArgs(method, route)
	if bodyArgs == nil {
		bodyArgs = taskHTTPArgs(path)
	}
	var args []modproto.Arg
	for _, segment := range strings.Split(route, "/") {
		if !strings.HasPrefix(segment, "{") || !strings.HasSuffix(segment, "}") {
			continue
		}
		name := segment[1 : len(segment)-1]
		arg := modproto.Arg{Name: name, Required: true, Help: "Resource " + name}
		for i, candidate := range bodyArgs {
			if candidate.Name == name {
				arg = candidate
				bodyArgs = append(bodyArgs[:i], bodyArgs[i+1:]...)
				break
			}
		}
		args = append(args, arg)
	}
	args = append(args, bodyArgs...)
	for i := range args {
		if args[i].Flag == "" {
			args[i].Flag = strings.ReplaceAll(args[i].Name, "_", "-")
		}
		if args[i].Type == "" {
			args[i].Type = modproto.ArgString
		}
	}
	return args
}

// taskResultTypes declares the result type of every task route; taskRoute
// refuses a path the table lacks.
var taskResultTypes = map[string]func(modkit.Command) modkit.Command{
	"tasks.queue.list":              modkit.WithResult[TaskQueueList],
	"tasks.queue.create":            modkit.WithResult[tasks.Queue],
	"tasks.queue.get":               modkit.WithResult[tasks.Queue],
	"tasks.queue.update":            modkit.WithResult[tasks.Queue],
	"tasks.list":                    modkit.WithResult[tasks.TaskPage],
	"tasks.create":                  modkit.WithResult[tasks.Task],
	"tasks.get":                     modkit.WithResult[tasks.TaskDetail],
	"tasks.update":                  modkit.WithResult[tasks.Task],
	"tasks.export":                  modkit.WithResult[tasks.TransferBundle],
	"tasks.import":                  modkit.WithResult[tasks.Task],
	"tasks.claim":                   modkit.WithResult[tasks.Task],
	"tasks.move":                    modkit.WithResult[tasks.Task],
	"tasks.complete":                modkit.WithResult[tasks.Task],
	"tasks.comments.list":           modkit.WithResult[TaskCommentList],
	"tasks.comments.add":            modkit.WithResult[tasks.CommentResult],
	"tasks.waits.dismiss":           modkit.WithResult[tasks.DismissWaitsResult],
	"tasks.relations.list":          modkit.WithResult[TaskRelationList],
	"tasks.relations.add":           modkit.WithResult[tasks.Relation],
	"tasks.relations.delete":        modkit.WithResult[TaskRelationDeleted],
	"tasks.events":                  modkit.WithResult[TaskEventList],
	"tasks.principals":              modkit.WithResult[tasks.PrincipalInfo],
	"tasks.queue.pool.set":          modkit.WithResult[tasks.AgentPool],
	"tasks.queue.pool.delete":       modkit.WithResult[TaskAgentPoolDeleted],
	"tasks.queue.pool.list":         modkit.WithResult[TaskAgentPoolList],
	"tasks.queue.pool.get":          modkit.WithResult[tasks.AgentPool],
	"tasks.queue.trigger.list":      modkit.WithResult[TaskTriggerList],
	"tasks.queue.trigger.create":    modkit.WithResult[tasks.QueueWorkflowTrigger],
	"tasks.queue.trigger.delete":    modkit.WithResult[TaskTriggerDeleted],
	"tasks.advance":                 modkit.WithResult[tasks.TransitionRequest],
	"tasks.artifacts.set":           modkit.WithResult[tasks.Artifact],
	"tasks.artifacts.list":          modkit.WithResult[TaskArtifactList],
	"tasks.artifacts.get":           modkit.WithResult[TaskArtifactHistory],
	"tasks.workflow.get":            modkit.WithResult[tasks.WorkflowView],
	"tasks.budget":                  modkit.WithResult[tasks.TaskBudget],
	"tasks.workflow.requests.get":   modkit.WithResult[tasks.TransitionRequest],
	"tasks.workflow.requests.retry": modkit.WithResult[tasks.TransitionRequest],
	"tasks.workflow.runs.list":      modkit.WithResult[TaskScriptRunList],
	"tasks.workflow.runs.get":       modkit.WithResult[tasks.ScriptRun],
	"tasks.workflow.runs.log":       modkit.WithResult[TaskRunLog],
	"tasks.workflow.move":           modkit.WithResult[tasks.Task],
	"tasks.workflow.upgrade":        modkit.WithResult[tasks.Task],
	"tasks.workflow.resume":         modkit.WithResult[tasks.Task],
	"tasks.workflow.watch":          modkit.WithResult[tasks.ScriptRun],
	"tasks.workflow.reassign":       modkit.WithResult[tasks.Task],
	"tasks.cancel":                  modkit.WithResult[tasks.Task],
	"tasks.requeue":                 modkit.WithResult[tasks.Task],
	"tasks.queue.workflow.set":      modkit.WithResult[tasks.QueueWorkflow],
	"tasks.queue.workflow.get":      modkit.WithResult[tasks.QueueWorkflow],
	"tasks.queue.workflow.clear":    modkit.WithResult[TaskQueueWorkflowCleared],
	"tasks.queue.secret.set":        modkit.WithResult[TaskQueueSecretSet],
	"tasks.queue.secret.ls":         modkit.WithResult[TaskQueueSecretList],
	"tasks.queue.source.ls":         modkit.WithResult[TaskQueueSourceList],
	"tasks.queue.source.log":        modkit.WithResult[TaskRunLog],
	"tasks.queue.secret.rm":         modkit.WithResult[TaskQueueValueRemoved],
	"tasks.queue.env.set":           modkit.WithResult[TaskQueueEnvSet],
	"tasks.queue.env.ls":            modkit.WithResult[TaskQueueEnvList],
	"tasks.queue.env.rm":            modkit.WithResult[TaskQueueValueRemoved],
}

// stringOrStrings is the schema of a list the CLI sends comma-separated and an
// HTTP client may send as a JSON array.
var stringOrStrings = map[string]any{"oneOf": []any{
	map[string]any{"type": "string"},
	map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
}}

// taskWireArgs derives the arguments of a native task route from its request
// in the taskwire.Specs table, without the path parameters routeArgs adds. It
// returns nil for a route the table does not own.
func taskWireArgs(method, route string) []modproto.Arg {
	spec, ok := taskwire.SpecForRoute(method, route)
	if !ok {
		return nil
	}
	args := []modproto.Arg{}
	for _, field := range taskwire.Fields(spec.Request) {
		if !field.HTTP || strings.Contains(route, "{"+field.Name+"}") {
			continue
		}
		arg := modproto.Arg{Name: field.Name, Required: field.HTTPRequired, Help: field.Help}
		switch field.Kind {
		case taskwire.KindInt, taskwire.KindInt64:
			arg.Type = modproto.ArgInt
		case taskwire.KindBool, taskwire.KindOptBool:
			arg.Type = modproto.ArgBool
		case taskwire.KindStrings:
			arg.Schema = stringOrStrings
		case taskwire.KindOptFloat:
			arg.Schema = map[string]any{"type": "number"}
		}
		if field.Enum != nil {
			arg.Schema = map[string]any{"type": "string", "enum": field.Enum}
		}
		args = append(args, arg)
	}
	return args
}

// taskHTTPArgs are the body arguments of a task route the taskwire.Specs table
// does not own.
func taskHTTPArgs(path string) []modproto.Arg {
	switch path {
	case "tasks.queue.update":
		return []modproto.Arg{
			{Name: "name", Help: "Queue name"},
			{Name: "description", Help: "Queue description"},
			{Name: "owners", Help: "Owner agents, comma-separated or a list", Schema: stringOrStrings},
			{Name: "responsible_agent", Help: "Responsible agent"},
			{Name: "revision", Type: modproto.ArgInt, Required: true, Help: "Expected current revision"},
		}
	case "tasks.queue.create":
		return []modproto.Arg{
			{Name: "prefix", Required: true, Help: "Queue key prefix"},
			{Name: "name", Required: true, Help: "Queue name"},
			{Name: "description", Help: "Queue description"},
			{Name: "owners", Help: "Owner agents, comma-separated or a list", Schema: stringOrStrings},
			{Name: "responsible_agent", Flag: "responsible-agent", Help: "Responsible agent"},
		}
	case "tasks.import":
		return []modproto.Arg{{Name: "bundle", Type: modproto.ArgJSONObject, Required: true,
			Help:   "Bundle returned by tasks.export on the source daemon",
			Schema: map[string]any{"type": "object"}}}
	case "tasks.queue.pool.set":
		return poolMutationArgs(modproto.Arg{Name: "agents", Required: true, Help: "Explicit agent names", Schema: map[string]any{"type": "array", "items": map[string]any{"type": "string"}}})
	case "tasks.queue.pool.delete":
		return []modproto.Arg{{Name: "revision", Type: modproto.ArgInt, Required: true, Help: "Expected current revision"}, {Name: "idempotency_key", Required: true, Help: "Stable retry key"}}
	case "tasks.queue.trigger.create":
		return []modproto.Arg{{Name: "pattern", Required: true, Help: "Sender glob a letter to the queue must match, such as module:* or module:telegram"}, {Name: "correlation_key", Help: "Value the letter's data.correlation_key must equal"}, {Name: "action", Required: true, Help: "Declared workflow trigger action"}}
	case "tasks.queue.trigger.delete":
		return []modproto.Arg{{Name: "id", Type: modproto.ArgInt, Required: true, Help: "Resource id"}}
	case "tasks.queue.source.log":
		return []modproto.Arg{{Name: "max_bytes", Type: modproto.ArgInt, Help: "Largest log tail to return in bytes (default 65536, maximum 1048576)"}}
	case "tasks.queue.workflow.set":
		return []modproto.Arg{{Name: "ref", Required: true, Help: "Workflow image reference, name:tag"}, {Name: "revision", Type: modproto.ArgInt, Help: "Expected current binding revision (zero for a new binding)"}}
	case "tasks.queue.workflow.clear":
		return []modproto.Arg{{Name: "revision", Type: modproto.ArgInt, Required: true, Help: "Expected current binding revision"}}
	case "tasks.queue.secret.set":
		return []modproto.Arg{{Name: "value", Help: "Secret value, stored as given; the CLI reads stdin when --value is absent"}}
	case "tasks.queue.env.set":
		return []modproto.Arg{{Name: "value", Help: "Env value, stored as given; the CLI also takes it as the third argument or reads stdin"}}
	case "tasks.events":
		return []modproto.Arg{{Name: "after", Type: modproto.ArgInt, Help: "Resume after sequence"}, {Name: "limit", Type: modproto.ArgInt, Help: "Maximum events"}}
	default:
		return nil
	}
}

// poolMutationArgs are the arguments of a pool change: primary, the expected
// revision and the retry key.
func poolMutationArgs(primary modproto.Arg) []modproto.Arg {
	return []modproto.Arg{primary, {Name: "revision", Type: modproto.ArgInt, Required: true, Help: "Expected current revision (zero for a new pool)"}, {Name: "idempotency_key", Required: true, Help: "Stable retry key"}}
}
