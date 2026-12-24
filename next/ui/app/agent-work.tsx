import { useEffect, useRef, useState } from "react";
import {
  ArrowUp,
  CalendarClock,
  Check,
  ChevronDown,
  ChevronRight,
  Clock3,
  Ellipsis,
  Folder,
  Mail,
  Play,
  RefreshCw,
  Settings2,
  Square,
  TriangleAlert,
} from "lucide-react";
import { Conversation } from "./conversation";
import { Panel, Settings } from "./agent-settings";
import { type Agent, type Run, conflict, images } from "./agent-data";

export function AgentImage({
  index,
  agents,
}: {
  index: number;
  agents: Agent[];
}) {
  const name = images[index];
  return (
    <div className="profile">
      <div className="line">
        <h1>{name}</h1>
        <code>latest</code>
      </div>
      <p>
        {
          [
            "General workspace with mail tools.",
            "Development tools and repository instructions.",
            "Documentation and editing tools.",
          ][index]
        }
      </p>
      <dl>
        <div>
          <dt>Tag</dt>
          <dd>{name}:latest</dd>
        </div>
        <div>
          <dt>Used by</dt>
          <dd>
            {agents
              .filter((a) => !a.removed && a.config.image === name)
              .map((a) => a.config.name)
              .join(", ") || "None"}
          </dd>
        </div>
        <div>
          <dt>Built</dt>
          <dd>Yesterday, 16:42</dd>
        </div>
      </dl>
    </div>
  );
}
function logs(run: Run) {
  return (
    run.journal ||
    [
      run.time + "  core   " + run.trigger,
      "shim   " + run.config.harness + " · " + run.config.model,
      ...run.entries.flatMap((e) =>
        "title" in e ? [e.title + "\n" + e.text] : [],
      ),
      "core   " + (run.error || run.status),
    ].join("\n")
  );
}
function Info({ rows }: { rows: Record<string, string> }) {
  return (
    <dl>
      {Object.entries(rows).map(([k, v]) => (
        <div key={k}>
          <dt>{k}</dt>
          <dd>{v}</dd>
        </div>
      ))}
    </dl>
  );
}
export function AgentWork({
  activity: a,
  change,
  remove,
}: {
  activity: Agent;
  change: (a: Agent) => void;
  remove: () => void;
}) {
  const [past, select] = useState<number>();
  const [panel, show] = useState("");
  const [notice, notify] = useState("");
  const menu = useRef<HTMLDivElement>(null);
  const field = useRef<HTMLTextAreaElement>(null);
  const latest = a.runs[0] as Run | undefined;
  const run = past ? a.runs.find((r) => r.number === past) : latest;
  const cfg = a.config;
  const running = run?.status === "Running",
    stopping = run?.status === "Stopping";
  const busy = latest?.status === "Running" || latest?.status === "Stopping";
  const steerable = running && run.config.harness !== "Claude Code";
  const blocked = !busy ? conflict(a) : "";
  const automatic = [
    cfg.mail ? "Mail" : "",
    cfg.timing === "Schedule"
      ? "Daily at " + cfg.at
      : cfg.timing === "Interval"
        ? "Every " + cfg.interval + " min"
        : "",
  ]
    .filter(Boolean)
    .join(" · ");
  const activeConfig = run && (past || busy) ? run.config : cfg;
  const close = () => show("");
  const settings = () => show("Agent settings");
  function update(patch: Partial<Agent>) {
    change({ ...a, ...patch });
  }
  function replace(r: Run, patch: Partial<Agent> = {}) {
    update({ ...patch, runs: [r, ...a.runs.slice(1)] });
  }
  function stop(disable = false) {
    if (latest && latest.status === "Running")
      replace(
        { ...latest, status: "Stopping" },
        disable ? { automatic: false } : {},
      );
    else if (disable) update({ automatic: false });
    close();
  }
  function start(text: string, mail = false) {
    if (busy || blocked) return;
    const next: Run = {
      config: cfg,
      number: (latest?.number || 0) + 1,
      time: new Date().toLocaleTimeString("en-GB", {
        hour: "2-digit",
        minute: "2-digit",
      }),
      trigger: mail ? "Mail from operator" : "Manual",
      duration: "",
      status: "Running",
      progress: "Checking the workspace…",
      entries: [
        ...a.mailbox.map((letter) => ({
          kind: "prompt" as const,
          text: "Mail from operator · " + letter,
        })),
        {
          kind: "prompt",
          text: text || cfg.task || "Run the image instructions.",
        },
      ],
    };
    update({
      runs: [next, ...a.runs],
      bound: cfg.policy === "Persistent" ? cfg : undefined,
      draft: mail ? a.draft : "",
      mailbox: [],
    });
    if (!mail) select(undefined);
    close();
  }
  function send() {
    if (past || blocked || stopping) return;
    if (!running) return start(a.draft.trim());
    if (!steerable || !a.draft.trim()) return;
    replace(
      {
        ...run,
        preview: false,
        progress: "Working on your follow-up…",
        entries: [...run.entries, { kind: "prompt", text: a.draft.trim() }],
      },
      { draft: "" },
    );
  }
  function toggleActions() {
    menu.current?.togglePopover();
  }
  useEffect(() => {
    const keys = (e: KeyboardEvent) => {
      if (panel || document.querySelector("dialog[open]")) return;
      if (e.key === "F2") {
        e.preventDefault();
        toggleActions();
      }
      if (e.key === "F6") {
        e.preventDefault();
        if (menu.current?.matches(":popover-open")) menu.current.hidePopover();
        settings();
      }
    };
    window.addEventListener("keydown", keys);
    return () => window.removeEventListener("keydown", keys);
  }, [panel]);
  useEffect(() => {
    if (!notice) return;
    const id = setTimeout(() => notify(""), 3200);
    return () => clearTimeout(id);
  }, [notice]);
  function action(title: string, fn = () => show(title)) {
    return (
      <button
        className={"item " + (title === "Remove agent" ? "danger" : "")}
        onClick={() => {
          if (menu.current?.matches(":popover-open"))
            menu.current.hidePopover();
          fn();
        }}
      >
        {title}
      </button>
    );
  }
  const snapshot = run?.config;
  const historyPanel = panel === "Iterations";
  const rules = panel === "Agent settings" || panel === "Automatic runs";
  return (
    <div className="conversation work">
      <div className="workbar">
        <button
          className="iteration"
          disabled={!run}
          onClick={() => show("Iterations")}
        >
          <span className={running ? "running-dot" : "rest-dot"} />
          {run ? "Iteration #" + run.number : "No iterations"}
          {run && <ChevronDown />}
        </button>
        <span className="run-state">{run?.status}</span>
        <button
          className="automation"
          aria-label={
            "Automatic runs: " + (a.automatic ? automatic : "Manual only")
          }
          title="Automatic runs"
          onClick={() => show("Automatic runs")}
        >
          <CalendarClock />
          {a.automatic ? automatic : "Manual only"}
        </button>
        <button
          className="agent-option"
          aria-label="Agent settings"
          title="Settings (F6)"
          onClick={settings}
        >
          <Settings2 />
          <span>Settings</span>
        </button>
        <button
          className="agent-option"
          aria-label="Actions"
          title="Actions (F2)"
          popoverTarget="agent-actions"
        >
          <Ellipsis />
          <span>Actions</span>
        </button>
        <div
          popover="auto"
          ref={menu}
          className="actions-menu"
          id="agent-actions"
        >
          {running && action("Cancel iteration", () => stop())}
          {running && action("Process status")}
          {steerable &&
            action("Send instructions", () => field.current?.focus())}
          {!busy &&
            !past &&
            !blocked &&
            action("Start one iteration", () => start(a.draft.trim()))}
          {a.automatic
            ? action("Stop agent")
            : !blocked &&
              action("Enable automatic runs", () => {
                update({ automatic: true });
                notify("Automatic runs enabled");
              })}
          {latest && action("Iterations")}
          {run && (
            <>
              <hr />
              {action("Iteration history")}
              {action("View logs")}
              {action("Iteration details")}
            </>
          )}
          <hr />
          {action("Agent details")}
          {action("Edit settings", settings)}
          {action("Send mail")}
          {action("More actions")}
        </div>
      </div>
      {notice && (
        <div role="status" className="toast">
          {notice}
        </div>
      )}
      {!run ? (
        <div className="no-run">
          <h1>Ready for the first iteration</h1>
          <p>
            Enter instructions below or run the agent with its saved settings.
          </p>
        </div>
      ) : (
        <Conversation
          key={run.number}
          entries={run.entries}
          origin={
            <div className="origin">
              {run.trigger.startsWith("Mail") ? (
                <Mail />
              ) : run.trigger === "Manual" ? (
                <Play />
              ) : (
                <Clock3 />
              )}
              {run.trigger}
              <time>{run.time}</time>
            </div>
          }
        >
          {run.journal && (
            <>
              <small>Native history unavailable. Showing the journal.</small>
              <pre className="journal">{run.journal}</pre>
            </>
          )}
          {run.error && (
            <div className="failure">
              <TriangleAlert />
              {run.error}
              <button className="outlined" onClick={() => show("View logs")}>
                View logs
              </button>
            </div>
          )}
          <div className="origin" role="status">
            {running || stopping ? (
              <>
                <RefreshCw className="spin" />
                {stopping ? "Stopping iteration…" : run.progress}
              </>
            ) : (
              <>
                {run.status === "Stopped" ? (
                  <Square />
                ) : run.error ? (
                  <TriangleAlert />
                ) : (
                  <Check />
                )}
                Iteration {run.status.toLowerCase()} · {run.duration}
              </>
            )}
          </div>
        </Conversation>
      )}
      <div className="compose">
        {past ? (
          <button className="outlined latest" onClick={() => select(undefined)}>
            Go to latest iteration
            <ChevronRight />
          </button>
        ) : blocked ? (
          <div className="failure">
            {blocked}
            <button className="outlined" onClick={() => show("Reset session")}>
              Reset session
            </button>
          </div>
        ) : (
          <form
            onSubmit={(e) => {
              e.preventDefault();
              send();
            }}
          >
            <textarea
              ref={field}
              disabled={stopping || (running && !steerable)}
              aria-label="Agent instructions"
              value={a.draft}
              onChange={(e) => update({ draft: e.target.value })}
              onKeyDown={(e) => {
                if (
                  e.key === "Enter" &&
                  !e.shiftKey &&
                  !e.nativeEvent.isComposing
                ) {
                  e.preventDefault();
                  send();
                }
              }}
              placeholder={
                stopping
                  ? "Stopping…"
                  : running
                    ? steerable
                      ? "Guide this iteration"
                      : "Claude Code cannot accept input during a run"
                    : "Add instructions for the next run (optional)"
              }
              rows={2}
            />
            <div className="controls">
              <span>
                {activeConfig.harness} · {activeConfig.model} ·{" "}
                {activeConfig.effort}
              </span>
              {busy ? (
                <>
                  <button
                    type="button"
                    className="halt"
                    aria-label="Stop iteration"
                    title="Cancel iteration"
                    disabled={stopping}
                    onClick={() => stop()}
                  >
                    <Square />
                  </button>
                  {steerable && a.draft.trim() && (
                    <button className="send" aria-label="Send instructions">
                      <ArrowUp />
                    </button>
                  )}
                </>
              ) : (
                <button className="outlined manual">
                  <Play />
                  Run now
                </button>
              )}
            </div>
          </form>
        )}
        <div className="meta">
          <span title={activeConfig.cwd}>
            <Folder />
            {activeConfig.cwd.replace("/home/agent/", "~/")}
          </span>
          <span>Session · {activeConfig.policy}</span>
        </div>
      </div>
      {rules && (
        <Settings
          initial={cfg}
          active={busy}
          run={panel === "Automatic runs"}
          close={close}
          save={(config) => {
            update({ config });
            close();
            notify(busy ? "Saved for the next iteration" : "Settings saved");
          }}
        />
      )}
      {panel && !rules && (
        <Panel key={panel} title={panel} close={close}>
          {historyPanel &&
            a.runs.map((r) => (
              <button
                key={r.number}
                className={"item choose-run " + (run === r ? "active" : "")}
                onClick={() => {
                  select(r === latest ? undefined : r.number);
                  close();
                }}
              >
                <span>
                  #{r.number} · {r.trigger}
                  <small>
                    {[r.time, r.status, r.duration].filter(Boolean).join(" · ")}
                  </small>
                </span>
                {r === run && <Check />}
              </button>
            ))}
          {panel === "More actions" && (
            <>
              {action("Model usage")}
              {run && action("Proxy transcript")}
              {action("Assign image")}
              {!busy &&
                (a.bound || a.reset || cfg.policy === "Persistent") &&
                action("Reset session")}
              {!busy && action("Remove agent")}
            </>
          )}
          {panel === "Agent details" && (
            <Info
              rows={{
                Agent: cfg.name,
                Image: cfg.image + ":latest",
                Harness: cfg.harness,
                Model: cfg.model,
                Directory: cfg.cwd,
                Mode: "Session",
                Policy: cfg.policy,
                "Automatic runs": a.automatic ? automatic : "Disabled",
                "Queued mail": String(a.mailbox.length),
              }}
            />
          )}
          {run && snapshot && (
            <>
              {panel === "Iteration details" && (
                <Info
                  rows={{
                    Iteration: "#" + run.number,
                    Trigger: run.trigger,
                    Started: run.time,
                    Status: run.status,
                    Harness: snapshot.harness,
                    Model: snapshot.model,
                    Directory: snapshot.cwd,
                    Image: snapshot.image,
                    Policy: snapshot.policy,
                  }}
                />
              )}
              {panel === "Process status" && (
                <Info
                  rows={{
                    Iteration: "#" + run.number,
                    Status: run.status,
                    Process: snapshot.harness,
                    Started: run.time,
                    Transport: "Session",
                  }}
                />
              )}
              {panel === "View logs" && (
                <pre className="journal">{logs(run)}</pre>
              )}
              {panel === "Iteration history" && (
                <pre className="journal">
                  {run.journal ||
                    run.entries
                      .map((e) => e.kind + " · " + e.text)
                      .join("\n\n")}
                </pre>
              )}
              {panel === "Proxy transcript" && (
                <pre className="journal">
                  {run.journal
                    ? "No requests recorded."
                    : snapshot.model +
                      " · #" +
                      run.number +
                      "\n\n" +
                      run.entries
                        .filter(
                          (e) => e.kind === "prompt" || e.kind === "reply",
                        )
                        .map((e) => e.kind + "\n" + e.text)
                        .join("\n\n")}
                </pre>
              )}
            </>
          )}
          {panel === "Model usage" && (
            <Info
              rows={{
                Agent: cfg.name,
                "Input tokens": a.runs.length ? "12,408" : "0",
                "Output tokens": a.runs.length ? "2,134" : "0",
                "Estimated cost": a.runs.length ? "$0.08" : "$0.00",
              }}
            />
          )}
          {panel === "Assign image" &&
            images.map((name) => (
              <button
                className="item"
                key={name}
                onClick={() => {
                  update({ config: { ...cfg, image: name } });
                  close();
                  notify("Image assigned for the next run");
                }}
              >
                {name}:latest{cfg.image === name && <Check />}
              </button>
            ))}
          {panel === "Send mail" && (
            <form
              onSubmit={(e) => {
                e.preventDefault();
                const text = String(
                  new FormData(e.currentTarget).get("message"),
                ).trim();
                if (!text) return;
                if (a.automatic && cfg.mail && !busy && !blocked)
                  start(text, true);
                else {
                  update({ mailbox: [...a.mailbox, text] });
                  close();
                  notify("Mail queued for the next iteration");
                }
              }}
            >
              <textarea
                name="message"
                required
                autoFocus
                placeholder={"Message to " + cfg.name}
                aria-label="Mail body"
              />
              <button className="action">Send mail</button>
            </form>
          )}
          {panel === "Stop agent" && (
            <>
              <p>
                Disable automatic runs
                {busy ? " and cancel the current iteration" : ""} for {cfg.name}
                ?
              </p>
              <button className="action" onClick={() => stop(true)}>
                Stop agent
              </button>
            </>
          )}
          {panel === "Reset session" && (
            <>
              <p>
                Forget the saved session and disable automatic runs? Iteration
                history will be kept.
              </p>
              <button
                className="action"
                onClick={() => {
                  update({ bound: undefined, reset: false, automatic: false });
                  close();
                  notify("Session reset");
                }}
              >
                Reset session
              </button>
            </>
          )}
          {panel === "Remove agent" && (
            <>
              <p>
                Remove {cfg.name} and its workspace, mail, iteration history and
                transcripts? This cannot be undone.
              </p>
              <button className="action danger" onClick={remove}>
                Remove agent
              </button>
            </>
          )}
        </Panel>
      )}
    </div>
  );
}
