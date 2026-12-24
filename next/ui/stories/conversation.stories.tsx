import { Mail, RefreshCw } from "lucide-react";
import {
  Conversation,
  Journal,
  Session,
  TimelineEvent,
  files,
} from "@tariboy/design-system";
import { Catalog } from "./catalog";
export default { title: "Patterns/Conversation", component: Conversation };
export const Messages = () => (
  <Catalog title="Conversation">
    <Session>
      <Conversation
        entries={[
          { kind: "prompt", text: "What changed in the agent settings?" },
          files(["core/agent.go", "core/agent_test.go"]),
          {
            kind: "reply",
            text: "The **timeout** is now preserved.\n\n|Field|Before|After|\n|---|---|---|\n|Timeout|120 s|120 s|",
          },
          {
            kind: "edit",
            title: "Edited core/agent.go",
            text: "- timeout = 0\n+ timeout = cfg.Timeout",
          },
          {
            kind: "command",
            title: "Ran go test ./core",
            text: "ok   core   0.41s",
          },
          {
            kind: "reply",
            text: "All tests passed. Run `go test ./core` to verify.",
          },
        ]}
      />
    </Session>
  </Catalog>
);
export const Running = () => (
  <Catalog title="Iteration">
    <Session agent>
      <Conversation
        origin={
          <TimelineEvent>
            <Mail />
            Mail from reviewer<time>10:34</time>
          </TimelineEvent>
        }
        entries={[
          { kind: "prompt", text: "Reproduce the timeout regression." },
          files(["core/agent.go"]),
        ]}
      >
        <TimelineEvent status busy>
          <RefreshCw />
          Checking settings…
        </TimelineEvent>
      </Conversation>
    </Session>
  </Catalog>
);
export const JournalFallback = () => (
  <Catalog title="Iteration history">
    <Journal>
      {
        "09:00:00  core   Iteration started by mail\n09:00:01  shim   Session connected\n09:00:47  core   Completed successfully"
      }
    </Journal>
  </Catalog>
);
