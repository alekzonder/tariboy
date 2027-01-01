export default {
  title: "Tasks Live/00 Overview",
  parameters: { layout: "fullscreen" },
};
const examples = [
  [
    "a-queue-ledger",
    "A · Queue Ledger",
    "Watch a change move through the queue.",
  ],
  [
    "b-activity-stream",
    "B · Activity Stream",
    "Open a task from a sequence of changes.",
  ],
  [
    "c-task-focus",
    "C · Task Focus",
    "Compare the previous and current values.",
  ],
];
export function DesignBrief() {
  return (
    <div className="catalog">
      <div className="examples">
        <h1>Tasks · Live updates</h1>
        <p>Studio A · Demo data · 0.1.0</p>
        <p>
          The first task stays put. Follow DEV-39 as its status, discussion and
          importance change.
        </p>
        <div className="directory">
          {examples.map(([id, title, copy]) => (
            <a
              target="_top"
              key={id}
              href={"/?path=/story/tasks-live-01-concepts-" + id + "--desktop"}
              style={{ display: "block", paddingBlock: 12 }}
            >
              <strong>{title}</strong>
              <br />
              {copy}
            </a>
          ))}
        </div>
        <h2>Try a disconnect</h2>
        <p>
          Open DEV-39 and start a comment. Choose Disconnect, then Next event
          twice. Reconnect and check the draft and the new position. Restart
          returns the simulated source to step zero.
        </p>
        <h2>What stays local</h2>
        <p>
          Each preview is independent. No comment leaves this page. The
          WebSocket demo receives synthetic updates from a local simulator.
          Other previews replay the same steps in memory.
        </p>
      </div>
    </div>
  );
}
export function DesignPrinciples() {
  return (
    <article className="catalog">
      <div className="examples">
        <h1>Keep the current task in view</h1>
        <p>
          Keep focus and drafts attached to the task key as ordering changes.
          Let people read the last known data during an outage. Wait for a fresh
          snapshot before allowing a send.
        </p>
      </div>
    </article>
  );
}
export function UserFlows() {
  return (
    <article className="catalog">
      <div className="examples">
        <h1>Follow DEV-39</h1>
        <ol>
          <li>Start in progress with Restart.</li>
          <li>alice switches to Waiting.</li>
          <li>A comment arrives.</li>
          <li>Importance changes from 3 to 1.</li>
          <li>alice marks the task Done.</li>
        </ol>
      </div>
    </article>
  );
}
export function Changelog() {
  return (
    <article className="catalog">
      <div className="examples">
        <h1>0.1.0 · Concept review</h1>
        <p>
          Three views of a single event sequence. The production API and
          Workbench are unchanged.
        </p>
      </div>
    </article>
  );
}
