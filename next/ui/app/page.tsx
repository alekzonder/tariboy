"use client";
import { AgentWork, AgentImage } from "./agent-work";
import {
  images,
  harnesses,
  initialActivity,
  newAgent,
  status,
} from "./agent-data";
import { Conversation, files, type Entry } from "./conversation";
import { Settings } from "./agent-settings";
import { useEffect, useRef, useState } from "react";
import {
  ArrowUp,
  Bot,
  Box,
  Check,
  ChevronDown,
  ChevronLeft,
  ChevronRight,
  CirclePlus,
  Plus,
  Folder,
  FolderOpen,
  PanelLeft,
  Pin,
  PinOff,
  Search,
  Settings2,
  X,
  type LucideIcon,
} from "lucide-react";

const folders = [
  "/home/agent/github/tariboy/next",
  "/home/agent/github/tariboy-store",
  "/home/agent/github/tariboy",
];
const defaults = {
  cwd: folders[0],
  harness: 0,
  model: "GPT-5.4",
  effort: "Medium",
  permission: "Default",
};
type Config = typeof defaults;
type Thread = Config & {
  id: number;
  title: string;
  pinned: boolean;
  messages: Entry[];
};
function example(
  id: number,
  title: string,
  harness: number,
  prompt: string,
  response: string,
  paths?: string[],
): Thread {
  return {
    ...defaults,
    id,
    title,
    harness,
    model: harnesses[harness].models[0],
    pinned: id === 1,
    cwd: folders[id === 4 ? 1 : 0],
    messages: [
      { kind: "prompt", text: prompt },
      ...(paths ? [files(paths)] : []),
      { kind: "reply", text: response },
    ],
  };
}
const initial = [
  example(
    1,
    "Workspace overview",
    0,
    "Where do I start with the Next runtime?",
    "The runtime lives in next/core. Start with the agent lifecycle in core/agent.go, then look at internal/api/core.go to see how the daemon exposes it.",
    ["core/agent.go", "internal/api/core.go"],
  ),
  example(
    2,
    "Thread permissions",
    1,
    "Check how a thread handles permission requests. Can we show the available choices in the conversation?",
    "Yes. The thread returns pending requests with the choices supported by the current harness. We can show those choices directly under the request.\n\nWhen the operator picks an option, send the thread ID, permission ID and choice together. If another client already answered, refresh the thread before showing any new actions.",
    [
      "internal/api/threads.go",
      "core/threads.go",
      "libs/harnesskit/session.go",
    ],
  ),
  example(
    3,
    "Agent settings",
    0,
    "Can I change the model without resetting the rest of the agent settings?",
    "Yes. Pass just the model and the agent name. The daemon keeps every setting you leave out.",
    ["core/agent_patch.go"],
  ),
  example(
    4,
    "Build the basic image",
    2,
    "What do I need to build the basic image?",
    "Open the images/basic directory and check Tariboyfile.yaml. The build reads the prompts and skills relative to that directory.",
  ),
  example(
    5,
    "Review iteration logs",
    0,
    "Which logs should I check for the last iteration?",
    "Start with the combined journal. Filter by core for lifecycle events or shim for execution details.",
  ),
  example(
    6,
    "Mail delivery",
    1,
    "When does an agent receive new mail?",
    "Queued mail is claimed at the start of an iteration. If automatic runs are enabled, a new letter can wake the agent.",
  ),
];
function Mark({ id }: { id: number }) {
  return (
    <svg
      width="16"
      height="16"
      viewBox="0 0 20 20"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.5"
      aria-hidden
    >
      {id === 1 ? (
        Array.from({ length: 12 }, (_, i) => (
          <path
            key={i}
            d="M10 1.4L10 10"
            transform={"rotate(" + i * 30 + " 10 10)"}
            strokeLinecap="round"
          />
        ))
      ) : id === 2 ? (
        <path d="M3 3h14v14H3zM8 8h6v6H8z" />
      ) : (
        <>
          <rect x="1.7" y="3" width="16.6" height="14" rx="6" />
          <path d="m6 8 2 2-2 2m4 0h4" />
        </>
      )}
    </svg>
  );
}
function Icon({
  icon: Element,
  label,
  onClick,
  active = false,
  disabled = false,
}: {
  icon: LucideIcon;
  label: string;
  onClick?: () => void;
  active?: boolean;
  disabled?: boolean;
}) {
  return (
    <button
      type="button"
      className={"icon " + (active ? "active" : "")}
      aria-label={label}
      title={label}
      onClick={onClick}
      disabled={disabled}
    >
      <Element />
    </button>
  );
}
function Picker({
  label,
  value,
  options,
  change,
  children,
}: {
  label: string;
  value: string;
  options: string[];
  change: (v: string) => void;
  children?: React.ReactNode;
}) {
  return (
    <label className="picker" title={label}>
      {children}
      {value}
      <ChevronDown />
      <select
        aria-label={label}
        value={value}
        onChange={(e) => change(e.target.value)}
      >
        {options.map((name) => (
          <option key={name}>{name}</option>
        ))}
      </select>
    </label>
  );
}
function Composer({
  config,
  onChange,
  send,
  empty,
}: {
  config: Config;
  onChange: (v: Config) => void;
  send: (text: string) => void;
  empty: boolean;
}) {
  const [text, setText] = useState("");
  const [path, setPath] = useState(config.cwd);
  const directory = useRef<HTMLDialogElement>(null);
  const field = useRef<HTMLTextAreaElement>(null);
  const { harness, model, effort, permission, cwd } = config;
  const submit = () => {
    if (text.trim()) {
      send(text.trim());
      setText("");
      field.current?.focus();
    }
  };
  return (
    <div className="compose">
      <form
        onSubmit={(e) => {
          e.preventDefault();
          submit();
        }}
      >
        <textarea
          ref={field}
          aria-label="Message"
          placeholder={
            empty ? "Describe a task or ask a question" : "Ask a follow-up"
          }
          rows={2}
          value={text}
          onChange={(e) => setText(e.target.value)}
          onKeyDown={(e) => {
            if (
              e.key === "Enter" &&
              !e.shiftKey &&
              !e.nativeEvent.isComposing
            ) {
              e.preventDefault();
              submit();
            }
          }}
        />
        <div className="controls">
          <Picker
            label="Harness"
            value={harnesses[harness].name}
            options={harnesses.map((h) => h.name)}
            change={(name) => {
              const id = harnesses.findIndex((h) => h.name === name);
              onChange({
                ...config,
                harness: id,
                model: harnesses[id].models[0],
              });
            }}
          >
            <Mark id={harness} />
          </Picker>
          <Picker
            label="Model"
            value={model}
            options={harnesses[harness].models}
            change={(model) => onChange({ ...config, model })}
          />
          <Picker
            label="Effort"
            value={effort}
            options={["Low", "Medium", "High"]}
            change={(effort) => onChange({ ...config, effort })}
          />
          <button
            className="send"
            disabled={!text.trim()}
            aria-label="Send message"
            title="Send message"
          >
            <ArrowUp />
          </button>
        </div>
      </form>
      <div className="meta">
        <button
          className="folder"
          title={cwd}
          aria-label="Working directory"
          onClick={() => {
            setPath(cwd);
            directory.current?.showModal();
          }}
        >
          <Folder />
          <span>{cwd.replace(/^\/home\/agent\//, "~/")}</span>
          <ChevronDown />
        </button>
        <Picker
          label="Permissions"
          value={permission}
          options={["Default", "Read only", "Full access"]}
          change={(permission) => onChange({ ...config, permission })}
        >
          <Settings2 />
        </Picker>
      </div>
      <dialog ref={directory} aria-label="Working directory">
        <form
          onSubmit={(e) => {
            e.preventDefault();
            onChange({ ...config, cwd: path.trim() });
            directory.current?.close();
          }}
        >
          <div className="line">
            <strong>Working directory</strong>
            <Icon
              icon={X}
              label="Close"
              onClick={() => directory.current?.close()}
            />
          </div>
          <input
            aria-label="Directory path"
            autoFocus
            value={path}
            onChange={(e) => setPath(e.target.value)}
            placeholder="/path/to/project"
          />
          {path.trim() && !path.trim().startsWith("/") && (
            <p role="alert">Enter an absolute path.</p>
          )}
          <div className="caption">Recent folders</div>
          {folders.map((f) => (
            <button
              type="button"
              className="item"
              key={f}
              onClick={() => setPath(f)}
            >
              <FolderOpen />
              <span>{f.replace("/home/agent/", "~/")}</span>
              {path === f && <Check />}
            </button>
          ))}
          <button className="action" disabled={!path.trim().startsWith("/")}>
            Use folder
          </button>
        </form>
      </dialog>
    </div>
  );
}
export default function Workspace() {
  const [work, updateWork] = useState(initialActivity);
  const [creating, create] = useState(false);
  const [threads, setThreads] = useState<Thread[]>(initial);
  const [draft, setDraft] = useState(defaults);
  const [search, query] = useState("");
  const [find, toggleFind] = useState(false);
  const [hidden, hide] = useState(false);
  const [drawer, open] = useState(false);
  const [trail, remember] = useState([{ page: "Threads", index: 0 }]);
  const [pos, position] = useState(0);
  useEffect(() => {
    const name = new URLSearchParams(location.search).get("agent");
    const i = initialActivity.findIndex((a) => a.config.name === name);
    if (i >= 0) {
      remember([{ page: "Agents", index: i }]);
    }
  }, []);
  const { page, index } = trail[pos];
  const id = page === "Threads" ? index : -1;
  const current = threads.find((t) => t.id === id);
  const isThreads = page === "Threads",
    image = page === "Agent images";

  const filtered = threads.filter((t) =>
    t.title.toLowerCase().includes(search.toLowerCase()),
  );
  const title = isThreads
    ? current?.title || "New thread"
    : image
      ? images[index]
      : work[index].config.name;
  function visit(next: number, group = "Threads") {
    open(false);
    if (page !== group || index !== next) {
      remember([...trail.slice(0, pos + 1), { page: group, index: next }]);
      position(pos + 1);
    }
  }
  function patch(changes: Partial<Thread>) {
    setThreads((ts) => ts.map((t) => (t.id === id ? { ...t, ...changes } : t)));
  }
  function send(text: string) {
    if (current)
      patch({ messages: [...current.messages, { kind: "prompt", text }] });
    else {
      const next = Date.now();
      setThreads([
        {
          ...draft,
          id: next,
          pinned: false,
          title: text.split("\n")[0],
          messages: [{ kind: "prompt", text }],
        },
        ...threads,
      ]);
      query("");
      visit(next);
    }
  }
  useEffect(() => {
    // Advance only simulated interactions. Keep the initial live example open for inspection.
    const timers = work.flatMap((agent, k) => {
      const run = agent.runs[0];
      if (!run) return [];
      const stopping = run.status === "Stopping";
      if (!stopping && (run.status !== "Running" || run.preview)) return [];
      const timer = window.setTimeout(
        () =>
          updateWork((prev) =>
            prev.map((current, i) => {
              if (i !== k || current.runs[0] !== run) return current;
              const next = { ...run };
              if (stopping) {
                next.status = "Stopped";
                next.duration = "By operator";
              } else if (run.entries.at(-1)?.kind === "prompt") {
                next.entries = [
                  ...run.entries,
                  {
                    kind: "reply",
                    text: "I’ll check the working directory and review the current changes.",
                  },
                ];
                next.progress = "Reading workspace…";
              } else if (run.entries.at(-1)?.kind === "reply") {
                next.entries = [
                  ...run.entries,
                  files(["README.md", "AGENTS.md"]),
                ];
                next.progress = "Reviewing the instructions…";
              } else {
                next.status = "Completed";
                next.duration = "6s";
                next.entries = [
                  ...run.entries,
                  {
                    kind: "reply",
                    text: "Workspace review complete. No files were changed in this example.",
                  },
                ];
              }
              return { ...current, runs: [next, ...current.runs.slice(1)] };
            }),
          ),
        stopping ? 600 : 2000,
      );
      return [timer];
    });
    return () => timers.forEach(clearTimeout);
  }, [work]);
  useEffect(() => {
    const handler = (e: KeyboardEvent) => {
      if (e.key === "Escape") open(false);
    };
    window.addEventListener("keydown", handler);
    return () => window.removeEventListener("keydown", handler);
  }, []);
  return (
    <main className={(hidden ? "hide " : "") + (drawer ? "drawer" : "")}>
      <header>
        <div className="wordmark">
          <svg width="22" height="21" viewBox="0 0 32 32" aria-hidden>
            <path
              fill="currentColor"
              d="M1 6h30l-5 7h-7L10 28H2l9-15H5zM22 16h7l-7 12h-7z"
            />
          </svg>
          Tariboy
        </div>
        <Icon
          label="Toggle sidebar"
          icon={PanelLeft}
          onClick={() =>
            matchMedia("(max-width:760px)").matches
              ? open(!drawer)
              : hide(!hidden)
          }
        />
        <div className="history">
          <Icon
            icon={ChevronLeft}
            label="Back"
            disabled={!pos}
            onClick={() => position(pos - 1)}
          />
          <Icon
            icon={ChevronRight}
            label="Forward"
            disabled={pos === trail.length - 1}
            onClick={() => position(pos + 1)}
          />
        </div>
        <span className="heading">{title}</span>
        {current && isThreads && (
          <Icon
            label={current.pinned ? "Unpin thread" : "Pin thread"}
            icon={current.pinned ? PinOff : Pin}
            onClick={() => patch({ pinned: !current.pinned })}
          />
        )}
      </header>
      <button
        className="shade"
        aria-label="Close sidebar"
        onClick={() => open(false)}
      />
      <aside>
        <div className="line">
          <button
            className="item new"
            onClick={() => {
              visit(0);
              query("");
              setDraft({ ...defaults, cwd: current?.cwd || draft.cwd });
            }}
          >
            <CirclePlus />
            New thread
          </button>
          <Icon
            label="Search threads"
            icon={Search}
            active={find}
            onClick={() => {
              toggleFind(!find);
              query("");
            }}
          />
        </div>
        <button
          className="item"
          onClick={() => {
            open(false);
            create(true);
          }}
        >
          <Plus />
          New agent
        </button>
        {find && (
          <input
            autoFocus
            aria-label="Search threads"
            value={search}
            onChange={(e) => query(e.target.value)}
            placeholder="Search threads"
          />
        )}
        {["Pinned", "Threads"].map((group, j) => {
          const entries = filtered.filter((t) => t.pinned === (j === 0));
          return (
            entries.length > 0 && (
              <details open key={group}>
                <summary>
                  {group}
                  <ChevronDown />
                </summary>
                {entries.map((t) => (
                  <button
                    className={"item " + (t.id === id ? "active" : "")}
                    key={t.id}
                    title={t.title}
                    onClick={() => visit(t.id)}
                  >
                    <Mark id={t.harness} />
                    <span>{t.title}</span>
                  </button>
                ))}
              </details>
            )
          );
        })}
        {!filtered.length && <p className="caption">No threads found</p>}
        {["Agents", "Agent images"].map((group, j) => (
          <details key={group} open={!j}>
            <summary>
              {group}
              <ChevronDown />
            </summary>
            {(j ? images : work.map((a) => a.config.name)).map((name, k) =>
              !j && work[k].removed ? null : (
                <button
                  key={name}
                  className={
                    "item " + (page === group && index === k ? "active" : "")
                  }
                  onClick={() => visit(k, group)}
                >
                  {j ? <Box /> : <Bot />}
                  <span>{name}</span>
                  {!j && (
                    <small className="activity" data-state={status(work[k])}>
                      {status(work[k])}
                    </small>
                  )}
                </button>
              ),
            )}
          </details>
        ))}
      </aside>
      <section className="canvas">
        {isThreads ? (
          <div className={"conversation " + (!current ? "empty" : "")}>
            {!current ? (
              <h1>What would you like to work on?</h1>
            ) : (
              <Conversation key={"thread-" + id} entries={current.messages} />
            )}
            <Composer
              key={id}
              config={current || draft}
              onChange={current ? patch : setDraft}
              send={send}
              empty={!current}
            />
          </div>
        ) : image ? (
          <AgentImage index={index} agents={work} />
        ) : (
          <AgentWork
            key={index}
            activity={work[index]}
            remove={() => {
              updateWork(
                work.map((item, k) =>
                  k === index
                    ? { ...newAgent(item.config), removed: true }
                    : item,
                ),
              );
              remember([{ page: "Threads", index: 0 }]);
              position(0);
            }}
            change={(next) =>
              updateWork(work.map((item, k) => (k === index ? next : item)))
            }
          />
        )}
      </section>
      {creating && (
        <Settings
          close={() => create(false)}
          taken={work.filter((a) => !a.removed).map((a) => a.config.name)}
          save={(config) => {
            updateWork([...work, newAgent(config)]);
            create(false);
            visit(work.length, "Agents");
          }}
        />
      )}
    </main>
  );
}
