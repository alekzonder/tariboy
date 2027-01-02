import { useState } from "react";
import {
  ReplyAutomation,
  ReplyFilter,
  ReplyRequests,
  WaitingFor,
} from "../src/replies";
import { Avatar, Status } from "./data";
import "./tokens.css";
import "./demo.css";
import "./workspace.css";
import "./replies.css";

export default { title: "Tasks/10 Replies" };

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
          <ReplyFilter
            recipients={["alice", "customer", "ben"]}
            change={setFilter}
          />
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
                <WaitingFor names={names} />
              </div>
              <Status status={status} />
            </div>
            <article className="task-detail">
              <div className="task-meta">
                DEV-42 <Status status={status} />
              </div>
              <h2>Prevent duplicate runs on reconnect</h2>
              <ReplyRequests
                requests={names.map((recipient) => ({
                  recipient,
                  comment_id: 125n,
                  created: "2027-01-01T12:30:00Z",
                }))}
                disabled={disabled}
                dismiss={(name) => {
                  setNames(names.filter((n) => n !== name));
                  if (names.length === 1 && mode !== "manual")
                    setStatus("In progress");
                }}
              />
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
        <section>
          <h3>Manage queues · DEV</h3>
          <ReplyAutomation mode={mode} disabled={disabled} change={setMode} />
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
