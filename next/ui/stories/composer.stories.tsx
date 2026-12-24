import { useState } from "react";
import { Square } from "lucide-react";
import {
  Composer,
  ComposerArea,
  DirectoryPicker,
  HarnessMark,
  IconButton,
  Picker,
  SendButton,
  Session,
} from "@tariboy/design-system";
import { Catalog } from "./catalog";

export default { title: "Patterns/Composer", component: Composer };
export function Thread() {
  const [value, set] = useState("");
  const [sent, send] = useState("");
  const [harness, choose] = useState("Codex");
  const [cwd, change] = useState("/home/agent/github/tariboy/next");
  return (
    <Catalog
      title="Thread composer"
      description="Enter sends a message. Shift + Enter starts a new line."
    >
      <ComposerArea
        meta={
          <DirectoryPicker
            cwd={cwd}
            home="/home/agent"
            change={change}
            folders={[
              "/home/agent/github/tariboy/next",
              "/home/agent/github/tariboy-store",
            ]}
          />
        }
      >
        <Composer
          label="Message"
          placeholder="Describe a task or ask a question"
          value={value}
          change={set}
          submit={() => {
            if (value.trim()) {
              send(value.trim());
              set("");
            }
          }}
        >
          <Picker
            label="Harness"
            value={harness}
            change={choose}
            options={["Codex", "Claude Code", "OpenCode"]}
          >
            <HarnessMark name={harness} />
          </Picker>
          <SendButton label="Send message" disabled={!value.trim()} />
        </Composer>
      </ComposerArea>
      {sent && <p role="status">Sent · {sent}</p>}
    </Catalog>
  );
}
export function Agent() {
  const [value, set] = useState("");
  const [stopped, stop] = useState(false);
  return (
    <Catalog title="Agent instructions">
      <Session agent>
        <ComposerArea meta={<span>Session · Persistent</span>}>
          <Composer
            label="Agent instructions"
            placeholder={stopped ? "Iteration stopped" : "Guide this iteration"}
            disabled={stopped}
            value={value}
            change={set}
            submit={() => set("")}
          >
            <span>Codex · GPT-5.4 · Medium</span>
            <IconButton
              variant="halt"
              icon={Square}
              label="Stop iteration"
              onClick={() => stop(true)}
              disabled={stopped}
            />
            {value.trim() && !stopped && (
              <SendButton label="Send instructions" />
            )}
          </Composer>
        </ComposerArea>
      </Session>
    </Catalog>
  );
}
