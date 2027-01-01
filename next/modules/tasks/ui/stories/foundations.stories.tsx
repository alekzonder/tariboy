import { Status } from "./data";
import { statuses } from "./states";
import "./tokens.css";
import "./demo.css";
export default { title: "Tasks/02 Foundations" };
export function Ledger() {
  return (
    <div className="catalog tasks-demo">
      <div className="examples">
        <h1>Queue Ledger</h1>
        <p>
          Use Golos Text for labels, task titles and discussion. Use JetBrains
          Mono for keys, priority and importance.
        </p>
        <div className="samples">
          {statuses.map((status) => (
            <Status key={status} status={status} />
          ))}
        </div>
        <div className="token-grid">
          {[
            "selected",
            "accent",
            "rule",
            "meta",
            "open",
            "working",
            "wait",
            "done",
          ].map((role) => (
            <div key={role} className="token">
              <span
                className="sample"
                style={{ background: "var(--task-" + role + ")" }}
              />
              <code>--task-{role}</code>
            </div>
          ))}
        </div>
        <h2>Reading order</h2>
        <p>
          Rank by priority, then lower importance, then creation order. Keep the
          key and the parent visible. At 900 px of available width, show the
          queue and task side by side.
        </p>
        <div className="samples">
          {[4, 8, 12, 16, 24].map((n) => (
            <div key={n}>
              <div
                style={{
                  width: n,
                  height: 24,
                  background: "var(--task-accent)",
                }}
              />
              {n} px
            </div>
          ))}
        </div>
        <p>
          Use 6 px corners for buttons, 7 px for fields and 14 px for panels.
          Keep shadows for overlays. Respect reduced motion when changing focus
          or selection.
        </p>
      </div>
    </div>
  );
}
