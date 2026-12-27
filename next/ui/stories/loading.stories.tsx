import { useEffect, useLayoutEffect, useRef, useState } from "react";
import type { Meta, StoryObj } from "@storybook/react-vite";
import {
  ArrowUpRight,
  ArrowUp,
  ArrowLeft,
  FolderOpen,
  Server,
  ShieldCheck,
  Check,
  Folder,
  SquarePen,
  Search,
  TriangleAlert,
  Square,
  X,
} from "lucide-react";
import {
  Skeleton,
  WorkspaceShell,
  Session,
  HarnessMark,
  Choice,
  ComposerArea,
  Composer,
  IconButton,
  Button,
  Prompt,
  Panel,
  TextInput,
} from "@tariboy/design-system";
import { busy, useChatStatus } from "../features/threads/chat-status";
import "./loading.css";

const stages = [
  "Projects",
  "Harnesses",
  "Settings",
  "Ready",
  "Checking model",
  "Creating",
  "History",
  "Conversation",
  "Uploading",
  "Sending",
  "Generating",
  "Cancelling",
  "Rejected",
  "Unknown",
] as const;
type Phase = (typeof stages)[number];
type Props = {
  phase: Phase;
  paused: boolean;
  delay: number;
  draft: string;
  message: string;
  updatedModel: string;
};
const meta = {
  title: "Patterns/Loading",
  args: {
    phase: "Ready",
    paused: true,
    delay: 1800,
    draft: "",
    message: "привет",
    updatedModel: "gpt-6.2-astra",
  },
  argTypes: {
    phase: { options: stages, control: "select" },
    paused: { control: "boolean" },
    delay: { control: { type: "range", min: 50, max: 6000, step: 50 } },
    draft: { control: "text" },
    message: { control: "text" },
    updatedModel: { control: "text" },
  },
  render: (args) => (
    <Preview
      key={[args.phase, args.draft, args.message, args.updatedModel].join("/")}
      {...args}
    />
  ),
} satisfies Meta<Props>;
export default meta;
type Story = StoryObj<typeof meta>;
const example =
  "Check the thread view at mobile and desktop widths.\nKeep the draft when the model changes.\nVerify that the send button stays in place.";
export const TryIt: Story = { args: { paused: false, phase: "Projects" } };
export const LoadingProjects: Story = { args: { phase: "Projects" } };
export const LoadingHarnesses: Story = { args: { phase: "Harnesses" } };
export const CheckingSettings: Story = { args: { phase: "Settings" } };
export const Ready: Story = { args: { phase: "Ready", draft: example } };
export const ChangingModel: Story = {
  args: { phase: "Checking model", draft: example },
};
export const CreatingThread: Story = {
  args: { phase: "Creating", draft: example },
};
export const LoadingHistory: Story = { args: { phase: "History" } };
export const Uploading: Story = {
  args: { phase: "Uploading", draft: "Review this file." },
};
export const Sending: Story = { args: { phase: "Sending" } };
export const SendingWithDraft: Story = {
  args: { phase: "Sending", draft: "One more thing…" },
};
export const Generating: Story = { args: { phase: "Generating" } };
export const Cancelling: Story = { args: { phase: "Cancelling" } };
export const Rejected: Story = { args: { phase: "Rejected" } };
export const DeliveryUnknown: Story = { args: { phase: "Unknown" } };

const projects = ["/tmp", "/work/tariboy", "/work/docs"];
const threads = [
  "Review chat layout",
  "Mobile navigation",
  "Inspect the build log",
];
const models = [
  "gpt-6.1-terra",
  "gpt-6.2-astra",
  "gpt-6.3-astra",
  "gpt-6.1-sol",
];
const basename = (path: string) =>
  path.split("/").filter(Boolean).at(-1) || "/";
const advance: Partial<Record<Phase, Phase>> = {
  Projects: "Harnesses",
  Harnesses: "Settings",
  Settings: "Ready",
  "Checking model": "Ready",
  History: "Conversation",
  Uploading: "Sending",
  Sending: "Generating",
  Generating: "Conversation",
  Cancelling: "Conversation",
};
function Preview({
  phase,
  paused,
  delay,
  draft,
  message,
  updatedModel,
}: Props) {
  const [step, move] = useState(phase);
  const [text, write] = useState(draft);
  const [files, attach] = useState<File[]>(() =>
    phase === "Uploading"
      ? [new File(["Release notes"], "release-notes.md")]
      : [],
  );
  const [messages, record] = useState<
    { text: string; reply?: boolean; files?: File[] }[]
  >(() =>
    ["Sending", "Generating", "Cancelling", "Rejected", "Unknown"].includes(
      phase,
    )
      ? [{ text: message }]
      : [],
  );
  const [model, pick] = useState(
    phase === "Checking model" ? updatedModel : models[0],
  );
  const [effort, think] = useState("Low"),
    [policy, permit] = useState("Automatic review"),
    [harness, tool] = useState("Codex");
  const [folder, choose] = useState(projects[0]),
    [panel, dialog] = useState(""),
    [query, type] = useState("");
  const [active, select] = useState(0);
  const input = useRef<HTMLTextAreaElement>(null),
    feed = useRef<HTMLDivElement>(null);
  const chat = ![
    "Projects",
    "Harnesses",
    "Settings",
    "Checking model",
    "Ready",
    "Creating",
  ].includes(step);
  const cold = step === "Projects",
    tools = cold || step === "Harnesses",
    checking = step === "Checking model",
    creating = step === "Creating",
    uploading = step === "Uploading";
  const waiting = step !== "Ready" && step !== "Conversation";
  const blocked = waiting && step !== "Generating";
  const failed = step === "Rejected" || step === "Unknown";
  const filled = !!text.trim() || !!files.length;
  function enqueue() {
    record((old) => [...old, { text: text.trim(), files }]);
    write("");
    attach([]);
    move("Sending");
  }
  function send() {
    if (blocked || (chat && !filled)) return;
    if (!chat) move("Creating");
    else if (files.length) move("Uploading");
    else enqueue();
    input.current?.focus();
  }
  useEffect(() => {
    if (paused || !waiting || failed) return;
    const timer = setTimeout(() => {
      if (step === "Creating") {
        select(-1);
        record([]);
        if (files.length) move("Uploading");
        else if (filled) enqueue();
        else move("Conversation");
        return;
      }
      if (uploading) {
        enqueue();
        return;
      }
      if (step === "Generating")
        record((old) => [
          ...old,
          {
            reply: true,
            text:
              old.at(-1)?.text === "привет"
                ? "Привет! Чем могу помочь?"
                : "I’ll check the layout at both widths.",
          },
        ]);
      const next = advance[step];
      if (next) move(next);
    }, delay);
    return () => clearTimeout(timer);
  }, [step, paused, delay]);
  useLayoutEffect(() => {
    if (feed.current) feed.current.scrollTop = feed.current.scrollHeight;
  }, [messages, step]);
  function navigate(index: number) {
    select(index);
    move(index < 0 ? "Harnesses" : "Conversation");
    choose(projects[index] ?? projects[0]);
    record([]);
    write("");
    attach([]);
    dialog("");
  }
  function project(path: string) {
    dialog("");
    if (path !== folder) {
      choose(path);
      move("Settings");
    }
    input.current?.focus();
  }
  const sidebar = (
    <>
      <div className="line">
        <strong className="workspace-switch">Default</strong>
      </div>
      <Button
        className="item studio-new"
        active={!chat}
        onClick={() => navigate(-1)}
      >
        <SquarePen />
        New thread
      </Button>
      <Button
        className="item studio-search"
        onClick={() => {
          type("");
          dialog("Search");
        }}
      >
        <Search />
        Search
      </Button>
      <nav className="studio-threads">
        <h2>Today</h2>
        {threads.map((title, i) => (
          <div key={title}>
            {i === 1 && <h2>Yesterday</h2>}
            <Button
              className="item"
              active={chat && active === i}
              onClick={() => navigate(i)}
            >
              <span>{title}</span>
              <time>{["16:05", "13:07", "08:27"][i]}</time>
              <small>{basename(projects[i])} · Local</small>
            </Button>
          </div>
        ))}
      </nav>
    </>
  );
  function directory() {
    type(folder);
    dialog("Open directory");
  }
  const progress = creating || step === "Sending";
  const status = useChatStatus(
    chat &&
      waiting &&
      !failed &&
      (progress
        ? "Sending…"
        : busy(step === "History" ? "Loading history…" : step + "…")),
  );
  const footer = chat ? (
    <>
      <span className="where">
        <Folder />
        Local · {folder}
      </span>
      {waiting ? (
        status.footer
      ) : (
        <span className="delivery" role="status">
          Ready
        </span>
      )}
    </>
  ) : (
    <>
      <Button
        className="studio-folder"
        disabled={cold || creating}
        onClick={directory}
      >
        <FolderOpen />
        <span>{basename(folder)}</span>
        <small>Local</small>
      </Button>
      <Choice
        label="Permissions"
        className="picker"
        value={policy}
        options={[
          "Default",
          "Read only",
          "Automatic review",
          "Deny restricted actions",
          "Full access",
          "Ask for approval",
        ]}
        disabled={waiting}
        change={permit}
      >
        <ShieldCheck />
      </Choice>
    </>
  );
  const form = (
    <ComposerArea meta={footer}>
      {!chat && (
        <span className="spoken" role="status">
          {waiting
            ? ((
                {
                  Projects: "Loading projects",
                  Harnesses: "Loading harnesses",
                  Settings: "Checking settings",
                  Creating: "Creating thread",
                } as Partial<Record<Phase, string>>
              )[step] ?? step)
            : ""}
        </span>
      )}
      <Composer
        label="Message"
        value={text}
        change={write}
        submit={() => filled && send()}
        inputRef={input}
        disabled={creating || uploading}
        attachments={{ files, missing: 0, change: attach, server: "Local" }}
        placeholder={
          chat ? "Ask a follow-up" : "Describe a task or ask a question…"
        }
      >
        {chat ? (
          <span className="details">
            <HarnessMark name={harness} />
            <strong>{harness}</strong> {model}
          </span>
        ) : (
          <>
            <Choice
              className="picker"
              label="Harness"
              value={harness}
              change={(t) => {
                tool(t);
                pick(t === "Codex" ? models[0] : "Default");
                move("Settings");
              }}
              disabled={tools || creating}
              options={["Codex", "Claude Code", "OpenCode"]}
            >
              <HarnessMark name={harness} />
            </Choice>
            <Choice
              className={"picker model" + (checking ? " checking" : "")}
              label="Model"
              busy={checking}
              value={model}
              custom
              change={(m) => {
                if (m !== model) {
                  pick(m);
                  move("Checking model");
                }
              }}
              disabled={waiting}
              options={harness === "Codex" ? models : ["Default"]}
            />
            <Choice
              className="picker"
              label="Effort"
              value={effort}
              change={think}
              disabled={waiting}
              options={["Low", "Medium", "High"]}
            />
          </>
        )}
        {uploading ? (
          <IconButton
            variant="send"
            icon={X}
            label="Cancel upload"
            onClick={() => move("Conversation")}
          />
        ) : (step === "Generating" && !filled) || step === "Cancelling" ? (
          <IconButton
            variant="send"
            className="stop"
            label="Stop generation"
            icon={Square}
            disabled={step === "Cancelling"}
            onClick={() => move("Cancelling")}
          />
        ) : (
          <IconButton
            variant="send"
            label={
              chat
                ? "Send"
                : filled
                  ? "Start thread and send"
                  : "Create empty thread"
            }
            busy={progress}
            disabled={blocked || (chat && !filled)}
            icon={chat || filled ? ArrowUp : ArrowUpRight}
            onClick={send}
          />
        )}
      </Composer>
    </ComposerArea>
  );
  return (
    <div className="studio loading-preview" data-phase={step}>
      <WorkspaceShell
        sidebar={sidebar}
        title={chat ? threads[active] || "New conversation" : "New thread"}
        navigationKey={String(chat) + active}
        back={() => navigate(chat ? -1 : 0)}
      >
        {chat ? (
          <Session>
            <div className="messages" ref={feed}>
              <div className="column">
                {step === "History" ? (
                  <Skeleton label="Loading conversation…" rows={3} />
                ) : (
                  active !== -1 && (
                    <>
                      <Prompt>
                        {threads[active] + " and summarize the changes."}
                      </Prompt>
                      <div className="reply">
                        {
                          [
                            "The composer moves when the project list appears. The second shift happens when model settings finish loading.",
                            "The controls wrap onto two rows. The model name stays visible and the send button is within reach.",
                            "The build has finished. The browser checks are still running.",
                          ][active]
                        }
                      </div>
                    </>
                  )
                )}
                {messages.map((m, i) =>
                  m.reply ? (
                    <div key={i} className="reply">
                      {m.text}
                    </div>
                  ) : (
                    <Prompt key={i}>
                      {[m.text, ...(m.files ?? []).map((f) => f.name)]
                        .filter(Boolean)
                        .join("\n")}
                    </Prompt>
                  ),
                )}
                {status.inline}
                {failed && (
                  <div className="failure">
                    <span role="alert">
                      <TriangleAlert />
                      {step === "Rejected"
                        ? "Message rejected. Session busy."
                        : "Delivery unknown. Check the conversation before resending."}
                    </span>
                    <div>
                      {step === "Rejected" && (
                        <Button onClick={() => move("Sending")}>Retry</Button>
                      )}
                      <Button
                        disabled={filled}
                        onClick={() => {
                          write(messages.at(-1)?.text ?? "");
                          attach(messages.at(-1)?.files ?? []);
                          record(messages.slice(0, -1));
                          move("Conversation");
                          input.current?.focus();
                        }}
                      >
                        Edit
                      </Button>
                      <Button
                        onClick={() => {
                          record(messages.slice(0, -1));
                          move("Conversation");
                        }}
                      >
                        Dismiss
                      </Button>
                    </div>
                  </div>
                )}
              </div>
            </div>
            {form}
          </Session>
        ) : (
          <div className="studio-start">
            <div className="studio-center">
              <h1>What are we working on?</h1>
              {form}
              <section className="studio-projects">
                <div className="line">
                  <h2>Recent projects</h2>
                  <Button disabled={creating} onClick={directory}>
                    <FolderOpen />
                    Open directory
                  </Button>
                </div>
                {projects.map((p) => (
                  <Button
                    className="item"
                    key={p}
                    disabled={creating || cold}
                    aria-pressed={p === folder}
                    onClick={() => project(p)}
                  >
                    <Folder />
                    <strong>{basename(p)}</strong>
                    <span>{p}</span>
                    <small>
                      <Server />
                      Local
                    </small>
                    <Check />
                  </Button>
                ))}
              </section>
              <Button className="studio-return" onClick={() => navigate(0)}>
                <ArrowLeft />
                Return to last thread
              </Button>
            </div>
          </div>
        )}
      </WorkspaceShell>
      {panel && (
        <Panel title={panel} close={() => dialog("")}>
          <TextInput
            aria-label={panel}
            className="path"
            value={query}
            onChange={(e) => type(e.target.value)}
          />
          {panel === "Search" ? (
            threads.map(
              (v, i) =>
                v.toLowerCase().includes(query.toLowerCase()) && (
                  <Button key={i} className="item" onClick={() => navigate(i)}>
                    {v}
                  </Button>
                ),
            )
          ) : (
            <Button
              variant="action"
              disabled={!query.startsWith("/")}
              onClick={() => project(query)}
            >
              Use directory
            </Button>
          )}
        </Panel>
      )}
    </div>
  );
}
