import { FilePath, type StoredFile } from "./attachments.tsx";
import { Button } from "./controls.tsx";
import { useLayoutEffect, useRef, useState, type ReactNode } from "react";
import {
  ArrowDown,
  ChevronRight,
  FilePenLine,
  Search,
  Terminal,
} from "lucide-react";
import Markdown, { type Components } from "react-markdown";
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
export function Message({ entry }: { entry: Entry }) {
  if (entry.kind === "prompt") return <Prompt>{entry.text}</Prompt>;
  if (entry.kind === "reply")
    return <MarkdownReply>{entry.text}</MarkdownReply>;
  return <ToolStep {...entry} />;
}
export function Prompt({
  children,
  attachments,
}: {
  children: string;
  attachments?: StoredFile[];
}) {
  return (
    <div className="bubble">
      {children}
      {attachments?.map((file) => (
        <FilePath key={file.path} file={file} />
      ))}
    </div>
  );
}
const replyComponents: Components = {
  a({ href, title, children }) {
    const url =
      href && typeof location !== "undefined"
        ? URL.parse(href, location.href)
        : null;
    const external =
      url &&
      (url.protocol === "https:" || url.protocol === "http:") &&
      url.origin !== location.origin;
    return (
      <a
        href={href}
        title={title}
        target={external ? "_blank" : undefined}
        rel={external ? "noopener noreferrer" : undefined}
      >
        {children}
      </a>
    );
  },
};

export function MarkdownReply({ children }: { children: string }) {
  return (
    <div className="reply markdown">
      <Markdown
        components={replyComponents}
        skipHtml
        remarkPlugins={[remarkGfm]}
        disallowedElements={["img"]}
      >
        {children}
      </Markdown>
    </div>
  );
}
export function ToolStep({
  kind,
  title,
  text,
  open,
  onToggle,
}: {
  kind: "files" | "edit" | "command";
  title: string;
  text: string;
  open?: boolean;
  onToggle?: (expanded: boolean) => void;
}) {
  const Icon =
    kind === "edit" ? FilePenLine : kind === "files" ? Search : Terminal;
  return (
    <details
      className="step"
      open={open}
      onToggle={(e) => onToggle?.(e.currentTarget.open)}
    >
      <summary>
        <Icon />
        <span>{title}</span>
        <ChevronRight />
      </summary>
      <pre>
        {text.split("\n").map((line, i) => (
          <div
            key={i}
            className={
              kind !== "edit"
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
      {more && <JumpToLatest onClick={bottom} />}
    </div>
  );
}

export function JumpToLatest({ onClick }: { onClick: () => void }) {
  return (
    <Button variant="outlined" className="jump" onClick={onClick}>
      <ArrowDown />
      New activity
    </Button>
  );
}
