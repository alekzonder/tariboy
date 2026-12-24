import { useEffect, useState, type ReactNode } from "react";
import { ChevronLeft, ChevronRight, PanelLeft } from "lucide-react";
import { Button, IconButton } from "./controls";

export function WorkspaceShell({
  title,
  back,
  forward,
  action,
  sidebar,
  children,
}: {
  title: string;
  back?: () => void;
  forward?: () => void;
  action?: ReactNode;
  sidebar: ReactNode;
  children: ReactNode;
}) {
  const [hidden, hide] = useState(false);
  const [drawer, open] = useState(false);
  const close = () => open(false);
  useEffect(() => {
    const handler = (e: KeyboardEvent) => {
      if (e.key === "Escape") close();
    };
    window.addEventListener("keydown", handler);
    return () => window.removeEventListener("keydown", handler);
  }, []);
  return (
    <main className={(hidden ? "hide " : "") + (drawer ? "drawer" : "")}>
      <TopBar
        title={title}
        action={action}
        back={back}
        forward={forward}
        toggle={() =>
          matchMedia("(max-width:760px)").matches
            ? open(!drawer)
            : hide(!hidden)
        }
      />
      <Button className="shade" aria-label="Close sidebar" onClick={close} />
      <Sidebar close={close}>{sidebar}</Sidebar>
      <section className="canvas">{children}</section>
    </main>
  );
}

export function SidebarActions({ children }: { children: ReactNode }) {
  return <div className="line">{children}</div>;
}
export function Caption({ children }: { children: ReactNode }) {
  return <p className="caption">{children}</p>;
}
export function Activity({ state }: { state: string }) {
  return (
    <small className="activity" data-state={state}>
      {state}
    </small>
  );
}

export function Session({
  agent,
  empty,
  children,
}: {
  agent?: boolean;
  empty?: boolean;
  children: ReactNode;
}) {
  return (
    <div
      className={
        "conversation" + (agent ? " work" : "") + (empty ? " empty" : "")
      }
    >
      {children}
    </div>
  );
}
export function EmptyState({
  title,
  children,
}: {
  title: string;
  children?: ReactNode;
}) {
  return children ? (
    <div className="no-run">
      <h1>{title}</h1>
      <p>{children}</p>
    </div>
  ) : (
    <h1>{title}</h1>
  );
}
export function HarnessMark({ name }: { name: string }) {
  return (
    <svg
      width="16"
      height="16"
      viewBox="0 0 20 20"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.5"
      aria-hidden
    >
      {name === "Claude Code" ? (
        Array.from({ length: 12 }, (_, i) => (
          <path
            key={i}
            d="M10 1.4L10 10"
            transform={"rotate(" + i * 30 + " 10 10)"}
            strokeLinecap="round"
          />
        ))
      ) : name === "OpenCode" ? (
        <path d="M3 3h14v14H3zM8 8h6v6H8z" />
      ) : (
        <>
          <rect x="1.7" y="3" width="16.6" height="14" rx="6" />
          <path d="m6 8 2 2-2 2m4 0h4" />
        </>
      )}
    </svg>
  );
}

export function Wordmark() {
  return (
    <div className="wordmark">
      <img src="/icon.svg" width="21" height="21" alt="" />
      Tariboy
    </div>
  );
}
export function TopBar({
  title,
  back,
  forward,
  action,
  toggle,
}: {
  title: string;
  back?: () => void;
  forward?: () => void;
  action?: ReactNode;
  toggle: () => void;
}) {
  return (
    <header>
      <Wordmark />
      <IconButton label="Toggle sidebar" icon={PanelLeft} onClick={toggle} />
      <div className="history">
        <IconButton
          icon={ChevronLeft}
          label="Back"
          disabled={!back}
          onClick={back}
        />
        <IconButton
          icon={ChevronRight}
          label="Forward"
          disabled={!forward}
          onClick={forward}
        />
      </div>
      <span className="heading">{title}</span>
      {action}
    </header>
  );
}
export function Sidebar({
  children,
  close,
}: {
  children: ReactNode;
  close?: () => void;
}) {
  return (
    <aside
      onClick={(e) => {
        if ((e.target as Element).closest("button.item")) close?.();
      }}
    >
      {children}
    </aside>
  );
}
