import { useLayoutEffect, useRef, useState, type ReactNode } from "react";
import {
  ArrowDown,
  ChevronRight,
  FilePenLine,
  Search,
  Terminal,
} from "lucide-react";
import Markdown from "react-markdown";
import remarkGfm from "remark-gfm";

export type Entry =
  | { kind: "prompt"; text: string }
  | { kind: "reply"; text: string }
  | { kind: "files" | "edit" | "command"; title: string; text: string };

export function files(paths: string[]): Entry {
  return {
    kind: "files",
    title:
      "Explored " + paths.length + (paths.length === 1 ? " file" : " files"),
    text: paths.join("\n"),
  };
}
function Message({ entry }: { entry: Entry }) {
  if (entry.kind === "prompt")
    return <div className="bubble">{entry.text}</div>;
  if (entry.kind === "reply")
    return (
      <div className="reply markdown">
        <Markdown
          skipHtml
          remarkPlugins={[remarkGfm]}
          disallowedElements={["img"]}
        >
          {entry.text}
        </Markdown>
      </div>
    );
  const Icon =
    entry.kind === "edit"
      ? FilePenLine
      : entry.kind === "files"
        ? Search
        : Terminal;
  return (
    <details className="step">
      <summary>
        <Icon />
        <span>{entry.title}</span>
        <ChevronRight />
      </summary>
      <pre>
        {entry.text.split("\n").map((line, i) => (
          <div
            key={i}
            className={
              entry.kind !== "edit"
                ? ""
                : line.startsWith("+")
                  ? "plus"
                  : line.startsWith("-")
                    ? "minus"
                    : ""
            }
          >
            {line}
          </div>
        ))}
      </pre>
    </details>
  );
}
export function Conversation({
  entries,
  origin,
  children,
}: {
  entries: Entry[];
  origin?: ReactNode;
  children?: ReactNode;
}) {
  const feed = useRef<HTMLDivElement>(null);
  const follow = useRef(true);
  const [more, setMore] = useState(false);
  function bottom() {
    const el = feed.current;
    if (el) el.scrollTop = el.scrollHeight;
    follow.current = true;
    setMore(false);
  }
  useLayoutEffect(() => {
    if (follow.current) bottom();
    else setMore(true);
  }, [entries.length, entries.at(-1)?.text]);
  return (
    <div className="feed-shell">
      <div
        className="messages"
        ref={feed}
        onScroll={(e) => {
          const el = e.currentTarget;
          follow.current =
            el.scrollHeight - el.scrollTop - el.clientHeight < 30;
          if (follow.current) setMore(false);
        }}
      >
        <div className="column">
          {origin}
          {entries.map((entry, i) => (
            <Message key={i} entry={entry} />
          ))}
          {children}
        </div>
      </div>
      {more && (
        <button className="jump outlined" onClick={bottom}>
          <ArrowDown />
          New activity
        </button>
      )}
    </div>
  );
}
