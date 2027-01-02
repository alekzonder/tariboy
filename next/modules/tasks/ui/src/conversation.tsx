import { useId, useState, useRef, useLayoutEffect } from "react";
import { Button, TextArea } from "@tariboy/design-system";
import { Avatar } from "./data";
import "./conversation.css";

export type Note = {
  id?: bigint;
  author: string;
  created?: string;
  time: string;
  text: string;
};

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
  loaded = true,
  post,
  agents,
  disabled,
  taskKey,
  draft,
  setDraft,
}: {
  notes: Note[];
  loaded?: boolean;
  agents: string[];
  post: (text: string) => Promise<string[] | undefined>;
  disabled: boolean;
  taskKey: string;
  draft: string;
  setDraft: (text: string) => void;
}) {
  const hint = useId();
  const feed = useRef<HTMLDivElement>(null);
  const following = useRef(true);
  const [unread, setUnread] = useState(false);
  const initialized = useRef(false);
  function jump(reveal = true) {
    const node = feed.current!;
    node.scrollTop = node.scrollHeight;
    const pane = node.closest<HTMLElement>(".ledger-detail");
    const form = node.nextElementSibling;
    if (reveal && pane && form) {
      const overlap =
        node.getBoundingClientRect().bottom - form.getBoundingClientRect().top;
      if (overlap > 0) pane.scrollTop += overlap;
    }
    following.current = true;
    setUnread(false);
  }
  useLayoutEffect(() => {
    if (!loaded) return;
    if (following.current) jump(initialized.current);
    else setUnread(true);
    initialized.current = true;
  }, [notes.length, loaded]);
  const [result, setResult] = useState("");
  const names = recipients(draft);
  const known = names.filter((name) => agents.includes(name));
  const [posting, setPosting] = useState(false);
  const canPost = !posting && !disabled && Boolean(draft.trim());
  return (
    <section className="task-conversation">
      <h3>
        Discussion
        {unread && (
          <Button onClick={() => jump()}>Jump to latest comment</Button>
        )}
      </h3>
      <div
        className="task-notes"
        ref={feed}
        role="region"
        aria-label="Comments"
        tabIndex={notes.length ? 0 : undefined}
        onScroll={(event) => {
          const node = event.currentTarget;
          following.current =
            node.scrollHeight - node.clientHeight - node.scrollTop < 24;
          if (following.current) setUnread(false);
        }}
      >
        {notes.map(({ id, author, created, time, text }, index) => (
          <div
            className="task-note"
            key={id ?? index}
            id={id === undefined ? undefined : "request-" + id}
            tabIndex={-1}
          >
            <Avatar name={author} />
            <div>
              <strong>{author}</strong>{" "}
              <time
                className="comment-time"
                dateTime={created}
                title={created ? new Date(created).toLocaleString() : undefined}
              >
                {created &&
                new Date(created).toDateString() !== new Date().toDateString()
                  ? new Date(created).toLocaleDateString() + " "
                  : null}
                {time}
              </time>
              <p>{text}</p>
            </div>
          </div>
        ))}
      </div>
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
          placeholder="Write a comment…"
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
            ) : draft ? (
              "Draft · " + taskKey
            ) : (
              "Mention an agent with @"
            ))}
        </div>
        <Button variant="action" type="submit" disabled={!canPost}>
          Post comment
        </Button>
      </form>
    </section>
  );
}
