import {
  useEffect,
  useRef,
  useState,
  type CSSProperties,
  type ReactNode,
  type Ref,
} from "react";
import { ChevronLeft, ChevronRight, PanelLeft, PanelRight } from "lucide-react";
import { Button, IconButton, Spinner } from "./controls.tsx";

export function WorkspaceShell({
  title,
  back,
  forward,
  action,
  sidebar,
  inspector,
  navigationKey,
  panels,
  children,
}: {
  title: string;
  back?: () => void;
  forward?: () => void;
  action?: ReactNode;
  sidebar: ReactNode;
  inspector?: ReactNode;
  navigationKey?: string;
  panels?: {
    sidebar: boolean;
    inspector: boolean;
    sidebarWidth: number;
    inspectorWidth: number;
    resize?(panel: "sidebar" | "inspector", width: number): void;
    toggle(panel: "sidebar" | "inspector"): void;
  };
  children: ReactNode;
}) {
  const [preview, setPreview] = useState<{
    sidebar?: number;
    inspector?: number;
  }>({});
  const [hiddenLocal, hide] = useState(false);
  const hidden = panels ? !panels.sidebar : hiddenLocal;
  const [collapsedLocal, collapse] = useState(false);
  const collapsed = panels ? !panels.inspector : collapsedLocal;
  const [drawer, open] = useState<"sidebar" | "inspector" | null>(null);
  const [mobile, setMobile] = useState(false);
  const sidebarButton = useRef<HTMLButtonElement>(null);
  const trigger = useRef<HTMLButtonElement>(null);

  function close() {
    open(null);
    if (trigger.current) {
      const button = trigger.current.isConnected
        ? trigger.current
        : sidebarButton.current;
      button?.focus();
    }
    trigger.current = null;
  }

  useEffect(() => {
    const media = window.matchMedia?.("(max-width:760px)");
    if (!media) return;
    const update = () => {
      setMobile(media.matches);
      close();
    };
    update();
    media.addEventListener("change", update);
    return () => media.removeEventListener("change", update);
  }, []);
  useEffect(close, [navigationKey]);
  useEffect(() => {
    if (!drawer) return;
    if (drawer === "inspector" && !inspector) close();
    const handler = (e: KeyboardEvent) => {
      if (
        e.key === "Escape" &&
        !e.defaultPrevented &&
        !document.querySelector("dialog[open]")
      )
        close();
    };
    window.addEventListener("keydown", handler);
    return () => window.removeEventListener("keydown", handler);
  }, [drawer, inspector]);

  function toggle(panel: "sidebar" | "inspector", button: HTMLButtonElement) {
    if (!mobile) {
      if (panels) panels.toggle(panel);
      else if (panel === "sidebar") hide(!hidden);
      else collapse(!collapsed);
    } else if (drawer === panel) close();
    else {
      trigger.current = button;
      open(panel);
    }
  }

  const showInspector =
    inspector && (mobile ? drawer === "inspector" : !collapsed);
  return (
    <main
      style={
        panels
          ? ({
              "--tb-sidebar":
                "min(28vw," + (preview.sidebar ?? panels.sidebarWidth) + "px)",
              "--tb-inspector":
                "min(28vw," +
                (preview.inspector ?? panels.inspectorWidth) +
                "px)",
            } as CSSProperties)
          : undefined
      }
      className={(!mobile && hidden ? "hide " : "") + (drawer ? "drawer" : "")}
    >
      <TopBar
        title={title}
        action={
          <>
            {action}
            {inspector && (
              <IconButton
                className="inspect"
                label="Toggle inspector"
                icon={PanelRight}
                aria-expanded={!!showInspector}
                onClick={(e) => toggle("inspector", e.currentTarget)}
              />
            )}
          </>
        }
        back={back}
        forward={forward}
        sidebarButton={sidebarButton}
        expanded={mobile ? drawer === "sidebar" : !hidden}
        toggle={(button) => toggle("sidebar", button)}
      />
      {drawer && (
        <Button
          className="shade"
          aria-label={"Close " + drawer}
          onClick={close}
        />
      )}
      {(!mobile || drawer === "sidebar") && (
        <Sidebar close={close}>{sidebar}</Sidebar>
      )}
      <section className="canvas" inert={!!drawer}>
        {children}
      </section>
      {showInspector && (
        <aside className="inspector" aria-label="Inspector">
          {inspector}
        </aside>
      )}
      {!mobile &&
        panels?.resize &&
        (["sidebar", "inspector"] as const).map(
          (panel) =>
            (panel === "sidebar" ? !hidden : !!showInspector) && (
              <Divider
                key={panel}
                panel={panel}
                width={
                  panel === "sidebar"
                    ? panels.sidebarWidth
                    : panels.inspectorWidth
                }
                preview={(width) => setPreview({ [panel]: width })}
                commit={(width) => {
                  setPreview({});
                  panels.resize?.(panel, width);
                }}
              />
            ),
        )}
    </main>
  );
}

function Divider({
  panel,
  width,
  preview,
  commit,
}: {
  panel: "sidebar" | "inspector";
  width: number;
  preview: (width?: number) => void;
  commit: (width: number) => void;
}) {
  const start = useRef<number | null>(null);
  const direction = panel === "sidebar" ? 1 : -1;
  const [max, setMax] = useState(400);
  useEffect(() => {
    const update = () =>
      setMax(Math.min(400, Math.floor(window.innerWidth * 0.28)));
    update();
    window.addEventListener("resize", update);
    return () => window.removeEventListener("resize", update);
  }, []);
  const current = Math.min(width, max);
  const clamp = (n: number) => Math.min(max, Math.max(200, Math.round(n)));
  const size = (x: number) =>
    clamp(current + direction * (x - (start.current ?? x)));
  return (
    <div
      role="separator"
      aria-label={"Resize " + panel}
      tabIndex={0}
      aria-orientation="vertical"
      aria-valuemin={200}
      aria-valuemax={max}
      aria-valuenow={current}
      className={"panel-divider " + panel + "-divider"}
      onPointerDown={(e) => {
        if (e.button !== 0 || !e.isPrimary) return;
        e.currentTarget.setPointerCapture(e.pointerId);
        start.current = e.clientX;
      }}
      onPointerMove={(e) => {
        if (start.current !== null && e.isPrimary) preview(size(e.clientX));
      }}
      onPointerUp={(e) => {
        if (start.current === null || !e.isPrimary) return;
        if (e.clientX !== start.current) commit(size(e.clientX));
        else preview();
        start.current = null;
      }}
      onLostPointerCapture={() => {
        start.current = null;
        preview();
      }}
      onKeyDown={(e) => {
        const next = {
          Home: 200,
          End: max,
          ArrowLeft: current - direction * 10,
          ArrowRight: current + direction * 10,
        }[e.key];
        if (next === undefined) return;
        e.preventDefault();
        commit(clamp(next));
      }}
    />
  );
}

export function SidebarActions({ children }: { children: ReactNode }) {
  return <div className="line">{children}</div>;
}
export function Caption({ children }: { children: ReactNode }) {
  return <p className="caption">{children}</p>;
}
export function Activity({ state, busy }: { state: string; busy?: boolean }) {
  return (
    <small className="activity" data-state={state}>
      {busy && <Spinner />}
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
  return <div className="wordmark">Tariboy</div>;
}
export function TopBar({
  title,
  back,
  forward,
  action,
  toggle,
  sidebarButton,
  expanded,
}: {
  title: string;
  back?: () => void;
  forward?: () => void;
  action?: ReactNode;
  toggle: (button: HTMLButtonElement) => void;
  sidebarButton?: Ref<HTMLButtonElement>;
  expanded?: boolean;
}) {
  return (
    <header>
      <Wordmark />
      <IconButton
        ref={sidebarButton}
        label="Toggle sidebar"
        icon={PanelLeft}
        aria-expanded={expanded}
        onClick={(e) => toggle(e.currentTarget)}
      />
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
      className="sidebar"
      aria-label="Sidebar"
      onClick={(e) => {
        if ((e.target as Element).closest("button.item,a[href]")) close?.();
      }}
    >
      {children}
    </aside>
  );
}
