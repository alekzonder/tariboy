import { useEffect, useRef, useState, type FormEvent } from "react";
import {
  Button,
  Field,
  Panel,
  Select,
  TextInput,
  TextArea,
  ValidationMessage,
  FormFooter,
} from "@tariboy/design-system";
import { assignees, priorities, type Task } from "./data";
import type { ItemsCreateParams } from "@tariboy/tasks-client";
import "./editor.css";

export type Values = Required<
  Pick<
    ItemsCreateParams,
    "title" | "description" | "assignee" | "priority" | "importance"
  >
>;
export function Editor({
  task,
  parent,
  queue,
  close,
  save,
  conflict,
  agents,
  server,
  disabled,
  error,
  initialTitle,
  invalidTitle,
  saving,
  retry,
}: {
  task?: Task;
  parent?: Task;
  queue: string;
  close: () => void;
  save: (values: Values) => void;
  conflict?: Task;
  agents: string[];
  server: string;
  disabled?: boolean;
  error?: string;
  initialTitle?: string;
  invalidTitle?: boolean;
  saving?: boolean;
  retry?: () => void;
}) {
  const title = useRef<HTMLInputElement>(null);
  const review = useRef<HTMLDivElement>(null);
  const [invalid, setInvalid] = useState(invalidTitle ? "title" : "");
  const [reviewing, reviewChanges] = useState(false);
  const [resolved, resolve] = useState<Task>();
  const kind = parent ? "subtask" : "task";
  const changed =
    task &&
    conflict &&
    (task.description !== conflict.description ||
      task.priority !== conflict.priority ||
      BigInt(task.importance ?? 0) !== BigInt(conflict.importance ?? 0));
  const blocked = disabled || saving;
  useEffect(() => {
    if (reviewing) review.current?.focus();
    else title.current?.focus();
  }, [reviewing]);
  function accept(remote: Task, keepMine: boolean) {
    const form = title.current!.form!;
    if (!keepMine) {
      title.current!.value = remote.title;
      if (changed) {
        form.querySelector<HTMLTextAreaElement>('[name="description"]')!.value =
          remote.description;
        form.querySelector<HTMLSelectElement>('[name="priority"]')!.value =
          remote.priority;
        form.querySelector<HTMLInputElement>('[name="importance"]')!.value =
          String(remote.importance ?? 0);
      }
      setInvalid("");
    }
    resolve(remote);
    reviewChanges(false);
  }
  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (blocked || reviewing) return;
    const form = event.currentTarget;
    const data = new FormData(form);
    const field = (name: string) => String(data.get(name)).trim();
    const rank = field("importance");
    const importance = /^[+-]?\d+$/.test(rank) ? BigInt(rank) : undefined;
    if (!field("title")) {
      setInvalid("title");
      title.current?.focus();
      return;
    }
    if (
      importance === undefined ||
      BigInt.asIntN(64, importance) !== importance
    ) {
      setInvalid("importance");
      form.querySelector<HTMLInputElement>('[name="importance"]')?.focus();
      return;
    }
    if (
      task &&
      conflict &&
      (!resolved || conflict.version !== resolved.version)
    ) {
      reviewChanges(true);
      return;
    }
    save({
      title: field("title"),
      description: String(data.get("description") ?? ""),
      assignee: task ? task.assignee : field("assignee"),
      priority: field("priority") as Values["priority"],
      importance,
    });
  }
  return (
    <Panel
      title={
        (task ? "Edit " + task.key : "New " + kind) +
        " in " +
        queue +
        " · " +
        server
      }
      close={close}
    >
      <form
        className="task-create task-editor"
        onSubmit={submit}
        aria-busy={saving}
      >
        {error && <ValidationMessage>{error}</ValidationMessage>}
        {retry && (
          <ValidationMessage>
            Couldn’t sync tasks.{" "}
            <Button type="button" onClick={retry}>
              Retry
            </Button>
          </ValidationMessage>
        )}
        <fieldset className="editor-fields" disabled={saving}>
          {parent && (
            <div className="editor-parent">
              Parent <strong>{parent.key}</strong> · {parent.title}
            </div>
          )}
          {reviewing && conflict && (
            <div
              role="alert"
              tabIndex={-1}
              ref={review}
              className="editor-review"
            >
              <strong>The task changed on {server}.</strong>
              <div>{conflict.title}</div>
              {changed && (
                <div>
                  {conflict.description}
                  <br />
                  {conflict.priority} · Importance {conflict.importance ?? 0}
                </div>
              )}
              <div>
                <Button
                  variant="outlined"
                  onClick={() => accept(conflict, false)}
                >
                  {changed ? "Use server values" : "Use server title"}
                </Button>
                <Button
                  variant="outlined"
                  onClick={() => accept(conflict, true)}
                >
                  Keep mine
                </Button>
              </div>
            </div>
          )}
          <Field label="Title" stacked>
            <TextInput
              ref={title}
              name="title"
              defaultValue={initialTitle ?? task?.title}
              aria-required
              aria-invalid={invalid === "title"}
              aria-describedby={
                invalid === "title" ? "editor-title-error" : undefined
              }
              onChange={() => setInvalid("")}
            />
          </Field>
          {invalid === "title" && (
            <ValidationMessage id="editor-title-error">
              Enter a task title.
            </ValidationMessage>
          )}
          <TextArea
            name="description"
            rows={3}
            label="Description (optional)"
            defaultValue={task?.description}
          />
          {!task && (
            <Field label="Assignee">
              <Select name="assignee" options={assignees(agents)} />
            </Field>
          )}
          <div className="editor-rank">
            <Field label="Priority">
              <Select
                name="priority"
                options={priorities}
                defaultValue={task?.priority ?? "P2"}
              />
            </Field>
            <Field label="Importance">
              <TextInput
                name="importance"
                defaultValue={String(task?.importance ?? 0)}
                aria-invalid={invalid === "importance"}
                aria-describedby={
                  invalid === "importance"
                    ? "editor-rank-error"
                    : "editor-rank-help"
                }
                onChange={() => setInvalid("")}
              />
            </Field>
          </div>
          {invalid === "importance" && (
            <ValidationMessage id="editor-rank-error">
              Enter a whole number from −9223372036854775808 to
              9223372036854775807.
            </ValidationMessage>
          )}
          <div id="editor-rank-help">
            For equal priorities, Importance 1 comes before 2.
          </div>
        </fieldset>
        <FormFooter>
          <Button onClick={close}>Cancel</Button>
          <Button
            type="submit"
            variant="action"
            disabled={blocked || reviewing}
          >
            {saving
              ? task
                ? "Saving changes…"
                : "Creating " + kind + "…"
              : task
                ? "Save changes"
                : "Create " + kind}
          </Button>
        </FormFooter>
      </form>
    </Panel>
  );
}
