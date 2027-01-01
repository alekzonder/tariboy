import { useState } from "react";
import { Button, Field, Select } from "@tariboy/design-system";
import { Avatar, Status } from "./data";
import "./tokens.css";
import "./demo.css";
import "./workspace.css";
import "./replies.css";

export default { title: "Tasks/10 Replies" };

const modes = [
  { value: "manual", label: "Manual" },
  { value: "semi", label: "Semi-automatic" },
  { value: "automatic", label: "Automatic" },
];
const help: Record<string, string> = {
  manual: "Only editors change the status. Mentions still request a reply.",
  semi: "Set Waiting yourself. The last reply restores the previous status if requests were pending when you paused.",
  automatic:
    "The first mention pauses open or in-progress work. The last reply restores the previous status.",
};
function Example({ state = "ready" }: { state?: string }) {
  const [mode, setMode] = useState("semi");
  const [names, setNames] = useState(
    state === "empty" ? [] : ["alice", "customer"],
  );
  const [status, setStatus] = useState(
    state === "empty" ? "In progress" : "Waiting",
  );
  const [filter, setFilter] = useState("");
  const disabled = state === "offline" || state === "loading";
  return (
    <main className="catalog tasks-demo work-ledger reply-example">
      <div className="examples">
        <div className="samples">
          <h2>DEV</h2>
          <Field label="Waiting for">
            <Select
              value={filter}
              onChange={(e) => setFilter(e.target.value)}
              options={[
                { value: "", label: "All tasks" },
                "alice",
                "customer",
                "ben",
              ]}
            />
          </Field>
        </div>
        {state === "loading" ? (
          <p role="status">Loading tasks…</p>
        ) : filter && !names.includes(filter) ? (
          <p>No matching tasks.</p>
        ) : (
          <div>
            <div className="reply-summary">
              <div>
                <strong>DEV-42 · Prevent duplicate runs on reconnect</strong>
                {!!names.length && (
                  <div>Waiting for {names.map((n) => "@" + n).join(", ")}</div>
                )}
              </div>
              <Status status={status} />
            </div>
            <article className="task-detail">
              <div className="task-meta">
                DEV-42 <Status status={status} />
              </div>
              <h2>Prevent duplicate runs on reconnect</h2>
              {!!names.length && (
                <section>
                  <h3>Waiting for replies</h3>
                  {names.map((name) => (
                    <div key={name} className="reply-row">
                      <Avatar name={name} />
                      <strong>@{name}</strong>
                      <a href="#request-125">#125 · Jan 1, 12:30</a>
                      <Button
                        disabled={disabled}
                        aria-label={"Dismiss request for " + name}
                        onClick={() => {
                          setNames(names.filter((n) => n !== name));
                          if (names.length === 1 && mode !== "manual")
                            setStatus("In progress");
                        }}
                      >
                        Dismiss
                      </Button>
                    </div>
                  ))}
                </section>
              )}
              {state === "error" && (
                <p role="alert">
                  Task changed. Review the latest requests before dismissing.
                </p>
              )}
              {state === "offline" && (
                <p role="status">Offline · Waiting for synchronization</p>
              )}
              <section>
                <h3>Discussion</h3>
                <div className="task-note" id="request-125" tabIndex={-1}>
                  <Avatar name="mira" />
                  <div>
                    <strong>mira</strong> <time>Jan 1, 12:30</time>
                    <p>
                      @alice Can you check the retry? @customer What timeout
                      should we use?
                    </p>
                  </div>
                </div>
              </section>
            </article>
          </div>
        )}
        <section className="reply-mode">
          <h3>Manage queues · DEV</h3>
          <Field label="Reply automation">
            <Select
              disabled={disabled}
              options={modes}
              value={mode}
              onChange={(e) => setMode(e.target.value)}
            />
          </Field>
          <p>
            {help[mode]}{" "}
            {mode !== "manual" &&
              (mode === "automatic"
                ? "Anyone who can comment can pause or resume work."
                : "Anyone who can comment can resume work by answering.")}
          </p>
        </section>
      </div>
    </main>
  );
}
export const Requests = () => <Example />;
export const Empty = () => <Example state="empty" />;
export const Loading = () => <Example state="loading" />;
export const Offline = () => <Example state="offline" />;
export const Conflict = () => <Example state="error" />;
