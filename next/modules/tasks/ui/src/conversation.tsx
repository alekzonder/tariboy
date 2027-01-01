import { useId, useState } from "react";
import { Button, TextArea } from "@tariboy/design-system";
import { Avatar } from "./data";
import "./conversation.css";

export type Note = { author: string; time: string; text: string };

// Preview the module's prose rules locally. Real recipients come from Tasks.
export function recipients(text: string) {
  let block = "",
    span = "",
    prose = "";
  for (const line of text.split("\n")) {
    const fence = line.match(
      /^ {0,3}(?:(?:[-+*]|\d{1,9}[.)])[ \t]+)?(`{3,}|~{3,})(.*)$/,
    );
    if (block) {
      if (fence?.[1].startsWith(block) && !fence[2].trim()) block = "";
      continue;
    }
    if (!span && fence && (fence[1][0] === "~" || !fence[2].includes("`"))) {
      block = fence[1];
      continue;
    }
    if (/^(?: {4}| *[\t>])/.test(line)) continue;
    for (const part of line.split(/(`+)/)) {
      if (part.startsWith("`")) {
        if (span === part) span = "";
        else if (!span) span = part;
      } else if (!span) prose += part + " ";
    }
  }
  const names = new Set<string>();
  for (const match of prose.matchAll(
    /(?:^|[\s\p{Ps}\p{Pi}"',;:!])@(agent:)?([\p{L}\p{N}_@.-]*)/gu,
  )) {
    const name = match[2].replace(/\.+$/, "");
    if (
      /^[a-z][a-z0-9_-]{0,62}$/.test(name) &&
      (name !== "customer" || match[1])
    )
      names.add(name);
  }
  return [...names];
}

export function Conversation({
  notes,
  post,
  agents,
  disabled,
  taskKey,
  draft,
  setDraft,
}: {
  notes: Note[];
  agents: string[];
  post: (text: string) => Promise<string[] | undefined>;
  disabled: boolean;
  taskKey: string;
  draft: string;
  setDraft: (text: string) => void;
}) {
  const hint = useId();
  const [result, setResult] = useState("");
  const names = recipients(draft);
  const known = names.filter((name) => agents.includes(name));
  const [posting, setPosting] = useState(false);
  const canPost = !posting && !disabled && Boolean(draft.trim());
  return (
    <section>
      <h3>Discussion</h3>
      {notes.map(({ author, time, text }, index) => (
        <div className="task-note" key={index}>
          <Avatar name={author} />
          <div>
            <strong>{author}</strong>{" "}
            <span className="comment-time">{time}</span>
            <p>{text}</p>
          </div>
        </div>
      ))}
      <form
        className="task-comment"
        onSubmit={async (event) => {
          event.preventDefault();
          if (!canPost) return;
          const form = event.currentTarget;
          setPosting(true);
          let unknown;
          try {
            unknown = await post(draft);
          } catch {
            setResult(
              "Comment not confirmed. Check the discussion before posting again.",
            );
            return;
          } finally {
            setPosting(false);
          }
          if (!unknown) return;

          setDraft("");
          setResult(
            unknown.length
              ? "Posted. Unknown recipients (@" +
                  unknown.join(", @") +
                  ") were not notified."
              : "Comment posted.",
          );

          form.querySelector("textarea")?.focus();
          requestAnimationFrame(() =>
            form.scrollIntoView?.({ block: "nearest" }),
          );
        }}
      >
        <TextArea
          hiddenLabel
          label={"Comment on " + taskKey}
          rows={2}
          placeholder={
            notes.length ? "Add a comment…" : "Start the discussion…"
          }
          readOnly={posting}
          value={draft}
          aria-describedby={hint}
          onChange={(event) => {
            setResult("");
            setDraft(event.target.value);
          }}
        />
        <div
          id={hint}
          role="status"
          className={known.length || result ? "comment-warning" : undefined}
        >
          {result ||
            (known.length ? (
              <>
                Posting notifies @{known.join(", @")} and grants access to the
                full history and all current and future subtasks.
              </>
            ) : (
              "Mention an agent with @"
            ))}
        </div>
        <Button variant="outlined" type="submit" disabled={!canPost}>
          Post comment
        </Button>
      </form>
    </section>
  );
}
