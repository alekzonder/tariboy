export default { title: "Tasks/00 Overview" };
const index = [
  [
    "Workspace",
    [
      ["06-pages--queue", "Open DEV queue"],
      ["05-layouts--server-selection", "Select a server"],
      ["06-pages--new-task", "Create a task"],
      ["04-patterns--filters", "Filter the queue"],
    ],
  ],
  [
    "Delegate work",
    [
      ["07-user-flows--assign-work", "Assign DEV-43"],
      ["07-user-flows--invite-agent", "Review a mention"],
      ["07-user-flows--review-completed-subtasks", "Close the parent"],
      ["07-user-flows--reopen-ancestors", "Reopen the branch"],
    ],
  ],
  [
    "Manage",
    [
      ["06-pages--manage-queues", "Queues and owners"],
      ["06-pages--branch-access", "Branch access"],
      ["06-pages--move-branch", "Move a branch"],
    ],
  ],
  [
    "Agent settings",
    [
      ["06-pages--agent-goal", "Pin a task for ben"],
      ["07-user-flows--resume-delivery", "Resume goal delivery"],
    ],
  ],
  [
    "Recovery",
    [
      ["09-edge-cases--edit-conflict", "Resolve a conflicting edit"],
      ["09-edge-cases--connection-lost", "Reconnect"],
      ["09-edge-cases--unconfirmed-save", "Check a save"],
      ["04-patterns--first-queue", "Create the first queue"],
    ],
  ],
] as const;
export function DesignBrief() {
  return (
    <div className="catalog">
      <div className="examples">
        <h1>Tasks · Queue Ledger</h1>
        <p>Studio A · Demo data · 0.3.0</p>
        <p>
          Start in DEV. Find out why DEV-42 is waiting, assign DEV-43 to alice
          and verify that it stays Open. Use the task menu for edits, moves and
          access. Changes stay in this example until you reload or leave.
        </p>
        {index.map(([group, items]) => (
          <section className="directory" key={group}>
            <h2>{group}</h2>
            <div>
              {items.map(([id, label]) => (
                <a
                  style={{ minHeight: 44 }}
                  key={id}
                  href={"./?path=/story/tasks-" + id}
                  target="_top"
                >
                  {label}
                </a>
              ))}
            </div>
          </section>
        ))}
        <p>
          Version 0.3.0 moves task goals to agent settings. Within a priority,
          smaller importance values come first. The three original concepts
          remain available for comparison.
        </p>
      </div>
    </div>
  );
}
