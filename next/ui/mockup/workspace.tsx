"use client";
import { AgentWork, AgentImage } from "./agent-work";
import {
  images,
  harnesses,
  initialActivity,
  newAgent,
  status,
} from "./agent-data";
import {
  Activity,
  SidebarActions,
  Caption,
  Composer,
  ComposerArea,
  Conversation,
  DirectoryPicker,
  Disclosure,
  EmptyState,
  HarnessMark,
  IconButton,
  ListItem,
  Picker,
  SearchInput,
  SendButton,
  Session,
  WorkspaceShell,
  files,
  type Entry,
} from "@tariboy/design-system";
import { Settings } from "./agent-settings";
import { useEffect, useRef, useState } from "react";
import {
  Bot,
  Box,
  CirclePlus,
  Plus,
  Pin,
  PinOff,
  Search,
  Settings2,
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
function ThreadComposer({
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
    <ComposerArea
      meta={
        <>
          <DirectoryPicker
            cwd={cwd}
            home="/home/agent"
            folders={folders}
            change={(cwd) => onChange({ ...config, cwd })}
          />
          <Picker
            label="Permissions"
            value={permission}
            options={["Default", "Read only", "Full access"]}
            change={(permission) => onChange({ ...config, permission })}
          >
            <Settings2 />
          </Picker>
        </>
      }
    >
      <Composer
        inputRef={field}
        label="Message"
        value={text}
        change={setText}
        submit={submit}
        placeholder={
          empty ? "Describe a task or ask a question" : "Ask a follow-up"
        }
      >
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
          <HarnessMark name={harnesses[harness].name} />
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
        <SendButton label="Send message" disabled={!text.trim()} />
      </Composer>
    </ComposerArea>
  );
}
type Page = "Threads" | "Agents" | "Agent images";
export default function Workspace({
  initialPage = "Threads",
  initialIndex = 0,
}: {
  initialPage?: Page;
  initialIndex?: number;
}) {
  const [work, updateWork] = useState(initialActivity);
  const [creating, create] = useState(false);
  const [threads, setThreads] = useState<Thread[]>(initial);
  const [draft, setDraft] = useState(defaults);
  const [search, query] = useState("");
  const [find, toggleFind] = useState(false);
  const [trail, remember] = useState([
    { page: initialPage, index: initialIndex },
  ]);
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
  function visit(next: number, group: Page = "Threads") {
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
  return (
    <WorkspaceShell
      title={title}
      back={pos ? () => position(pos - 1) : undefined}
      forward={pos === trail.length - 1 ? undefined : () => position(pos + 1)}
      action={
        current &&
        isThreads && (
          <IconButton
            label={current.pinned ? "Unpin thread" : "Pin thread"}
            icon={current.pinned ? PinOff : Pin}
            onClick={() => patch({ pinned: !current.pinned })}
          />
        )
      }
      sidebar={
        <>
          <SidebarActions>
            <ListItem
              onClick={() => {
                visit(0);
                query("");
                setDraft({ ...defaults, cwd: current?.cwd || draft.cwd });
              }}
            >
              <CirclePlus />
              New thread
            </ListItem>
            <IconButton
              label="Search threads"
              icon={Search}
              active={find}
              onClick={() => {
                toggleFind(!find);
                query("");
              }}
            />
          </SidebarActions>
          <ListItem
            onClick={() => {
              create(true);
            }}
          >
            <Plus />
            New agent
          </ListItem>
          {find && (
            <SearchInput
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
                <Disclosure title={group} open key={group}>
                  {entries.map((t) => (
                    <ListItem
                      active={t.id === id}
                      key={t.id}
                      title={t.title}
                      onClick={() => visit(t.id)}
                    >
                      <HarnessMark name={harnesses[t.harness].name} />
                      <span>{t.title}</span>
                    </ListItem>
                  ))}
                </Disclosure>
              )
            );
          })}
          {!filtered.length && <Caption>No threads found</Caption>}
          {(["Agents", "Agent images"] as const).map((group, j) => (
            <Disclosure title={group} key={group} open={!j}>
              {(j ? images : work.map((a) => a.config.name)).map((name, k) =>
                !j && work[k].removed ? null : (
                  <ListItem
                    key={name}
                    active={page === group && index === k}
                    onClick={() => visit(k, group)}
                  >
                    {j ? <Box /> : <Bot />}
                    <span>{name}</span>
                    {!j && <Activity state={status(work[k])} />}
                  </ListItem>
                ),
              )}
            </Disclosure>
          ))}
        </>
      }
    >
      {isThreads ? (
        <Session empty={!current}>
          {!current ? (
            <EmptyState title="What would you like to work on?" />
          ) : (
            <Conversation key={"thread-" + id} entries={current.messages} />
          )}
          <ThreadComposer
            key={id}
            config={current || draft}
            onChange={current ? patch : setDraft}
            send={send}
            empty={!current}
          />
        </Session>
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
    </WorkspaceShell>
  );
}
