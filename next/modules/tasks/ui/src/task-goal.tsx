import { useState } from "react";
import { Button, Disclosure, Field, Select } from "@tariboy/design-system";
import "./task-goal.css";

type Assignment = {
  key: string;
  title: string;
  priority: string;
  importance?: number | bigint;
  queue: string;
  status: string;
  assignee: string;
};
type Props = {
  agent: string;
  rows: readonly Assignment[];
  current?: string;
  pinned?: string;
  paused?: boolean;
  busy?: boolean;
  onPin: (key: string) => void;
  onReset: () => void;
};

export function TaskGoal({
  agent,
  rows,
  current,
  pinned,
  paused,
  busy,
  onPin,
  onReset,
}: Props) {
  const [choice, choose] = useState("");
  const eligible = rows.filter(
    (row) =>
      row.assignee === agent &&
      ["open", "in_progress"].includes(
        row.status.toLowerCase().replace(" ", "_"),
      ),
  );
  const goal = eligible.find((row) => row.key === (pinned || current));
  const target =
    eligible.find((row) => row.key === choice) ?? goal ?? eligible[0];
  return (
    <Disclosure title="Task goal" open>
      <div className="tasks-goal" data-paused={paused}>
        <div role="status" className="tasks-goal-summary">
          <span>
            {agent} · {pinned ? "Pinned goal · Saved" : "Automatic selection"}
          </span>
          {goal ? (
            <>
              <strong>
                <code>{goal.key}</code> {goal.title}
              </strong>
              <span>
                {goal.queue} · {goal.priority} · Importance{" "}
                {String(goal.importance ?? 0)}
              </span>
            </>
          ) : pinned || current ? (
            <strong>{pinned || current}</strong>
          ) : (
            <strong>No current goal</strong>
          )}
          {pinned && current && current !== pinned && (
            <span>Current iteration · {current}</span>
          )}
          {paused && <b>Run failed. Pin or reset to resume.</b>}
        </div>
        {target ? (
          <>
            <Field label="Task to pin" stacked>
              <Select
                options={eligible.map((row) => ({
                  value: row.key,
                  label:
                    (row.key.length > 16
                      ? row.key.slice(0, 6) + "…" + row.key.slice(-9)
                      : row.key) +
                    " · " +
                    row.title,
                }))}
                disabled={busy}
                value={target.key}
                onChange={(event) => choose(event.target.value)}
              />
            </Field>
            {target.key !== goal?.key && (
              <span role="status">
                <code>{target.key}</code> {target.title}
              </span>
            )}
          </>
        ) : (
          <span>
            Assign an open or in-progress task to {agent} to pin a goal.
          </span>
        )}
        <span>
          Goal changes save separately and apply next iteration. Reset restores
          automatic selection.
        </span>
        <div className="tasks-goal-actions">
          <Button
            type="button"
            disabled={busy || (!pinned && !paused)}
            onClick={onReset}
          >
            Reset goal
          </Button>
          <Button
            type="button"
            variant="outlined"
            disabled={busy || !target || (!paused && target.key === pinned)}
            onClick={() => onPin(target.key)}
          >
            Pin goal
          </Button>
        </div>
      </div>
    </Disclosure>
  );
}
