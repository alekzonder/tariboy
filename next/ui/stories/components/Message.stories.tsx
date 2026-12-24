import { Message } from "@tariboy/design-system";
import { example } from "../examples";
export default {
  title: "Components/Message",
  component: Message,
  decorators: [example],
};
export const Prompt = () => (
  <Message
    entry={{ kind: "prompt", text: "What changed in the agent settings?" }}
  />
);
export const Markdown = () => (
  <Message
    entry={{
      kind: "reply",
      text: "The **timeout** is now preserved. Run `go test ./core` to verify.",
    }}
  />
);
export const Table = () => (
  <Message
    entry={{
      kind: "reply",
      text: "|Field|Before|After|\n|---|---|---|\n|Timeout|120 s|120 s|",
    }}
  />
);
export const CodeBlock = () => (
  <Message
    entry={{
      kind: "reply",
      text: "~~~sh\ntariboy image build . --name basic\n~~~",
    }}
  />
);
export const Files = () => (
  <Message
    entry={{
      kind: "files",
      title: "Explored 2 files",
      text: "core/agent.go\ncore/agent_test.go",
    }}
  />
);
export const Diff = () => (
  <Message
    entry={{
      kind: "edit",
      title: "Edited core/agent.go",
      text: "- timeout = 0\n+ timeout = cfg.Timeout",
    }}
  />
);
export const Command = () => (
  <Message
    entry={{
      kind: "command",
      title: "Ran go test ./core",
      text: "ok   core   0.41s",
    }}
  />
);
