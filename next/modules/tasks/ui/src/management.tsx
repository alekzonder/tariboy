import { useState } from "react";
import {
  Button,
  Field,
  Select,
  TextInput,
  Panel,
  FormFooter,
  ValidationMessage,
} from "@tariboy/design-system";
import { Avatar, type Task } from "./data";
import { closed } from "./states";
import { ReplyAutomation, type ReplyMode } from "./replies";
import "./management.css";

const titles = {
  queues: "Manage queues",
  access: "Branch access",
  move: "Move branch",
};
export type ManagementMode = keyof typeof titles;
export type Change = {
  message: string;
  replyMode?: ReplyMode;
  owners?: Record<string, string[]>;
  access?: Record<string, string[]>;
  rows?: Task[];
  queue?: string;
  key?: string;
};
type Props = {
  mode: ManagementMode;
  agents: string[];
  disabled?: boolean;
  error?: string;
  task?: Task;
  rows: Task[];
  queue: string;
  replyModes?: Record<string, string>;
  owners: Record<string, string[]>;
  access: Record<string, string[]>;
  close: () => void;
  save: (change: Change) => void;
};

function Members({
  disabled,
  agents,
  mode,
  replyModes,
  owners,
  access,
  task,
  queue,
  close,
  save,
}: Props) {
  const [target, setTarget] = useState(queue || "New queue");
  const [replyMode, setReplyMode] = useState<ReplyMode>();
  const [error, setError] = useState("");
  const branch = mode === "access";
  const creating = target === "New queue";
  const key = branch ? task!.key : target;
  const initial = (branch ? access : owners)[key] ?? [];
  return (
    <form
      className="task-create task-manage"
      onSubmit={(event) => {
        event.preventDefault();
        if (disabled) return;
        const form = event.currentTarget;
        const data = new FormData(form);
        const members = data.getAll("agent").map(String);
        if (branch) {
          save({
            access: { ...access, [key]: members },
            message: "Access updated for " + key + ".",
          });
          return;
        }
        const prefix = creating ? String(data.get("prefix")).trim() : target;
        if (
          creating &&
          (!/^[A-Z][A-Z0-9]{0,31}$/.test(prefix) ||
            Object.hasOwn(owners, prefix))
        ) {
          setError(
            Object.hasOwn(owners, prefix)
              ? "This queue already exists."
              : "Start with A–Z. Use up to 32 uppercase letters or digits.",
          );
          form.querySelector("input")?.focus();
          return;
        }
        save({
          owners: { ...owners, [prefix]: members },
          queue: prefix,
          replyMode,
          message: creating
            ? "Queue " + prefix + " created."
            : "Queue updated for " + prefix + ".",
        });
      }}
    >
      {!branch && (
        <>
          {queue && (
            <Field label="Queue">
              <Select
                disabled={disabled}
                options={[...Object.keys(owners), "New queue"]}
                value={target}
                onChange={(event) => {
                  setTarget(event.target.value);
                  setReplyMode(undefined);
                  setError("");
                }}
              />
            </Field>
          )}
          {creating && (
            <Field label="Prefix">
              <TextInput
                disabled={disabled}
                name="prefix"
                placeholder="QA"
                aria-required
                aria-invalid={!!error}
                aria-describedby={error ? "prefix-error" : undefined}
                onChange={() => setError("")}
              />
            </Field>
          )}
          {error && (
            <ValidationMessage id="prefix-error">{error}</ValidationMessage>
          )}
        </>
      )}
      <fieldset key={key} disabled={disabled}>
        <legend>{branch ? "Comment access · " + key : "Queue owners"}</legend>
        <p>
          {branch
            ? "Selected agents can read the entire discussion and comment on this task and all current and future subtasks."
            : "Owners can create and edit any task in this queue."}
        </p>
        {[...new Set([...agents, ...initial])].map((agent) => (
          <label key={agent}>
            <Avatar name={agent} />
            {agent}
            <input
              type="checkbox"
              name="agent"
              value={agent}
              defaultChecked={initial.includes(agent)}
            />
          </label>
        ))}
      </fieldset>
      {!branch && (
        <ReplyAutomation
          mode={replyMode ?? replyModes?.[target] ?? "semi"}
          change={setReplyMode}
          disabled={disabled}
        />
      )}
      {branch && (
        <p>
          Removing a grant here keeps access from assignments, queue ownership
          and parent tasks. Previous messages stay in Mail.
        </p>
      )}
      <FormFooter>
        <Button onClick={close}>Cancel</Button>
        <Button variant="action" type="submit" disabled={disabled}>
          {branch ? "Save access" : creating ? "Create queue" : "Save queue"}
        </Button>
      </FormFooter>
    </form>
  );
}

function option(task: Task) {
  return { value: task.key, label: task.key + " · " + task.title };
}

function Move({
  disabled,
  task,
  rows,
  owners,
  save,
  close,
}: Props & { task: Task }) {
  const [target, setTarget] = useState(task.queue);
  const [parent, setParent] = useState(task.parent ?? "");
  const branch = new Set([task.key]);
  for (const key of branch)
    for (const row of rows) if (row.parent === key) branch.add(row.key);
  const parents = rows.filter(
    (row) =>
      row.queue === target &&
      !branch.has(row.key) &&
      (closed(task) || !closed(row)),
  );
  function move() {
    const moved = rows.map((row) => {
      if (!branch.has(row.key)) return row;
      return {
        ...row,
        queue: target,
        parent: row.key === task.key ? parent || undefined : row.parent,
      };
    });
    save({
      rows: moved,
      queue: target,
      key: task.key,
      message: task.key + " moved to " + (parent || target) + ".",
    });
  }
  return (
    <div className="task-create task-manage">
      <div className="manage-summary">
        <strong>
          {task.key} · {task.title}
        </strong>
        <p>
          {branch.size === 1
            ? "This task moves alone."
            : branch.size === 2
              ? "One subtask moves with this task."
              : branch.size - 1 + " subtasks move with this task."}
        </p>
      </div>
      <Field label="Destination queue">
        <Select
          disabled={disabled}
          options={Object.keys(owners)}
          value={target}
          onChange={(event) => {
            setTarget(event.target.value);
            setParent("");
          }}
        />
      </Field>
      <Field label="Parent task">
        <Select
          disabled={disabled}
          options={[
            { value: "", label: "No parent · Queue root" },
            ...parents.map(option),
          ]}
          value={parent}
          onChange={(event) => setParent(event.target.value)}
        />
      </Field>
      <p>
        Keys, assignments, discussions and direct grants stay with the branch.
        Owners and inherited access follow the new location.
      </p>
      <FormFooter>
        <Button onClick={close}>Cancel</Button>
        <Button
          variant="action"
          disabled={
            disabled ||
            (target === task.queue && parent === (task.parent ?? ""))
          }
          onClick={move}
        >
          Move branch
        </Button>
      </FormFooter>
    </div>
  );
}

export function Management(props: Props) {
  const { mode, task, close } = props;
  if (!task && (mode === "access" || mode === "move")) return null;
  return (
    <Panel title={titles[mode]} close={close}>
      {props.error && <ValidationMessage>{props.error}</ValidationMessage>}
      {mode === "move" && task ? (
        <Move {...props} task={task} />
      ) : (
        <Members {...props} />
      )}
    </Panel>
  );
}
