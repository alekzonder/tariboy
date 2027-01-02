import { Button, Field, Select } from "@tariboy/design-system";
import type {
  ItemsQueueModeParams,
  SchemaTasksItemsReplyRequest,
} from "@tariboy/tasks-client";
import { X } from "lucide-react";
import { Avatar } from "./data";
import "./replies.css";

export type ReplyMode = ItemsQueueModeParams["reply_mode"];
const modes: { value: ReplyMode; label: string }[] = [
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

export function ReplyAutomation({
  mode,
  change,
  disabled,
}: {
  mode: string;
  change: (mode: ReplyMode) => void;
  disabled?: boolean;
}) {
  return (
    <div className="reply-mode">
      <Field label="Reply automation">
        <Select
          disabled={disabled}
          options={modes}
          value={mode}
          onChange={(e) => change(e.target.value as ReplyMode)}
        />
      </Field>
      <p>
        {help[mode]}{" "}
        {mode !== "manual" &&
          (mode === "automatic"
            ? "Anyone who can comment can pause or resume work."
            : "Anyone who can comment can resume work by answering.")}
      </p>
    </div>
  );
}

export function ReplyFilter({
  recipients,
  initial,
  change,
}: {
  recipients: string[];
  initial?: string;
  change?: (name: string) => void;
}) {
  return (
    <Field label="Waiting for">
      <Select
        name="waitingFor"
        defaultValue={initial}
        onChange={(e) => change?.(e.target.value)}
        options={[{ value: "", label: "All tasks" }, ...recipients]}
      />
    </Field>
  );
}

export function WaitingFor({ names }: { names?: string[] | null }) {
  return names?.length ? (
    <span className="reply-names">
      Waiting for {names.map((n) => "@" + n).join(", ")}
    </span>
  ) : null;
}

export function ReplyRequests({
  requests,
  disabled,
  dismiss,
}: {
  requests?: SchemaTasksItemsReplyRequest[] | null;
  disabled?: boolean;
  dismiss: (name: string) => void;
}) {
  if (!requests?.length) return null;
  return (
    <section>
      <h3>Waiting for replies</h3>
      {requests.map(({ recipient, comment_id, created }) => (
        <div key={recipient} className="reply-row">
          <Avatar name={recipient} />
          <strong>@{recipient}</strong>
          <a
            href={"#request-" + comment_id}
            onClick={(event) => {
              event.preventDefault();
              const comment = document.getElementById("request-" + comment_id);
              comment?.focus({ preventScroll: true });
              comment?.scrollIntoView?.({ block: "center" });
            }}
          >
            #{comment_id} ·{" "}
            <time dateTime={created}>
              {new Date(created).toLocaleString([], {
                month: "short",
                day: "numeric",
                hour: "2-digit",
                minute: "2-digit",
              })}
            </time>
          </a>
          <Button
            disabled={disabled}
            aria-label={"Dismiss request for " + recipient}
            onClick={() => dismiss(recipient)}
          >
            <X aria-hidden />
          </Button>
        </div>
      ))}
    </section>
  );
}
