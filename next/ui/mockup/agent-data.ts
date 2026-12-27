import { files, type Entry } from "@tariboy/design-system";
export const images = ["basic", "developer", "docs"];
export const efforts = ["Low", "Medium", "High"];
export const harnesses = [
  { name: "Codex", models: ["GPT-5.4", "GPT-5.3 Codex"] },
  { name: "Claude Code", models: ["Opus 4.6", "Sonnet 4.6"] },
  { name: "OpenCode", models: ["GPT-5.4", "Sonnet 4.6"] },
];
export const defaultConfig = {
  name: "",
  image: "basic",
  harness: "Codex",
  model: "GPT-5.4",
  effort: "Medium",
  policy: "Persistent",
  cwd: "/home/agent/github/tariboy/next",
  task: "",
  timeout: "900",
  permission: "Default",
  capabilities: "mail",
  mail: true,
  timing: "Off",
  interval: "30",
  at: "09:00",
};
export type Config = typeof defaultConfig;
export type Run = {
  number: number;
  trigger: string;
  time: string;
  status: "Running" | "Completed" | "Stopping" | "Stopped" | "Failed";
  duration: string;
  entries: Entry[];
  config: Config;
  error?: string;
  journal?: string;
  progress?: string;
  preview?: boolean;
};
export type Agent = {
  config: Config;
  automatic: boolean;
  runs: Run[];
  draft: string;
  reset?: boolean;
  bound?: Config;
  removed?: boolean;
  mailbox: string[];
};
export function conflict(a: Agent) {
  if (a.reset)
    return "The previous session was lost. Review its history before resetting.";
  const b = a.bound;
  if (
    b &&
    (b.policy !== a.config.policy ||
      b.harness !== a.config.harness ||
      b.cwd !== a.config.cwd)
  )
    return "The saved session uses different settings. Restore them or reset the session.";
  return "";
}
export function status(a: Agent) {
  const state = a.runs[0]?.status;
  if (state === "Running") return "Working";
  if (a.reset) return "Reset";
  if (conflict(a)) return "Paused";
  return !state || state === "Completed" ? "Idle" : state;
}
const configs = [
  {
    ...defaultConfig,
    name: "developer",
    image: "developer",
    task: "Implement changes in the Next runtime. Run focused tests before reporting back.",
  },
  {
    ...defaultConfig,
    name: "reviewer",
    harness: "Claude Code",
    model: "Opus 4.6",
    timing: "Interval",
    task: "Review open pull requests and report issues by mail.",
  },
  {
    ...defaultConfig,
    name: "docs-writer",
    image: "docs",
    harness: "OpenCode",
    model: "Sonnet 4.6",
    timing: "Schedule",
    task: "Keep the operator guide up to date.",
  },
];
export function newAgent(config: Config): Agent {
  return { config, runs: [], automatic: false, draft: "", mailbox: [] };
}
const prompt = (text: string): Entry => ({ kind: "prompt", text });
const reply = (text: string): Entry => ({ kind: "reply", text });
export const initialActivity: Agent[] = configs.map((config, i) => {
  const common = { config, status: "Completed" as const, duration: "2m 14s" };
  const latest: Run[] = [
    {
      ...common,
      number: 42,
      trigger: "Mail from reviewer",
      time: "10:34",
      status: "Running",
      duration: "",
      preview: true,
      progress: "Editing core/agent.go…",
      entries: [
        prompt(
          "Changing an agent’s model clears the timeout. Can you reproduce this and fix it without changing the other settings?",
        ),
        reply(
          "I reproduced it. The update replaces the full configuration, so a missing timeout becomes zero. I’ll add a regression test first.",
        ),
        files([
          "core/agent.go",
          "internal/api/core.go",
          "internal/api/commands.go",
        ]),
        {
          kind: "edit",
          title: "Edited core/agent_test.go",
          text: '  saved, err := updateModel("GPT-5.4")\n- checkError(err)\n+ if err != nil { t.Fatal(err) }\n+ if saved.TimeoutSeconds != 120 {\n+     t.Fatal("timeout changed")\n+ }',
        },
        {
          kind: "command",
          title: "Ran go test ./core -run TestAgentPatch",
          text: "FAIL TestAgentPatch\nExpected 120 seconds, got 0",
        },
        reply(
          "The test failed as expected. I’ll merge only the fields supplied in the update, then validate the result before saving.",
        ),
      ],
    },
    {
      ...common,
      number: 42,
      trigger: "Interval · 30 min",
      time: "10:30",
      entries: [
        prompt(config.task),
        files(["core/agent.go", "internal/api/core.go"]),
        reply(
          "**One regression found** in `agent.update`. I sent the reproduction to developer.\n\n|Field|Before|After|\n|---|---|---|\n|Model|GPT-5.3 Codex|GPT-5.4|\n|Timeout|120 s|0 s|",
        ),
      ],
    },
    {
      ...common,
      number: 42,
      trigger: "Schedule · 09:00 UTC",
      time: "09:00",
      duration: "8s",
      status: "Failed",
      error:
        "The repository is read-only. Check the working directory before retrying.",
      entries: [
        prompt(config.task),
        {
          kind: "command",
          title: "Checked directory permissions",
          text: "docs/docs: permission denied",
        },
      ],
    },
  ];
  return {
    ...newAgent(config),
    bound: config,
    automatic: true,
    runs: [
      latest[i],
      {
        ...common,
        number: 41,
        trigger: "Manual",
        time: "Yesterday, 16:42",
        entries: [
          prompt(
            [
              "Check the image build failure.",
              "Review the release notes.",
              "Check the quickstart commands.",
            ][i],
          ),
          reply(
            [
              "Fixed the relative path in `Tariboyfile.yaml`. The image builds again.\n\n~~~sh\ntariboy image build . --name basic\n~~~",
              "Reviewed the release notes and sent two corrections.",
              "Verified all six commands with a fresh workspace.",
            ][i],
          ),
        ],
      },
      {
        ...common,
        number: 40,
        trigger: "Mail from operator",
        time: "Yesterday, 09:00",
        duration: "47s",
        journal:
          "09:00:00  core   Iteration started by mail\n09:00:01  shim   Session connected\n09:00:47  core   Completed successfully",
        entries: [],
      },
    ],
  };
});

const audit = {
  ...defaultConfig,
  name: "auditor",
  task: "Check dependency updates.",
};
initialActivity.push({
  ...newAgent(audit),
  reset: true,
  runs: [
    {
      number: 8,
      config: audit,
      time: "08:12",
      duration: "21s",
      status: "Failed",
      trigger: "Mail from operator",
      entries: [prompt(audit.task), files(["go.mod", "go.sum"])],
      error: "The saved session is no longer available.",
    },
  ],
});
