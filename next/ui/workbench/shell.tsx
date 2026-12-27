import { Studio, type StudioOptions } from "./studio";
import { useEffect, useRef, useState } from "react";
import { Bell, Search, Settings2 } from "lucide-react";
import {
  WorkspaceShell,
  EmptyState,
  Session,
  IconButton,
  Button,
  Toast,
  ValidationMessage,
} from "@tariboy/design-system";
import { Link, useServers, serverName } from "@tariboy/ui-sdk";
import { Boundary, useWorkbench } from "../runtime/provider";
import { useCommands } from "../runtime/commands";
import type { ModuleStatus } from "../runtime/modules/loader";
import { Servers } from "./servers";
import { Palette } from "./palette";
import { useAttention, Attention } from "./attention";
import { useLayout } from "./inspector";
import { Settings } from "./settings";

type Dialog = "palette" | "settings" | "attention";
export function Workbench({
  modules,
  studio,
}: { modules?: ModuleStatus; studio?: StudioOptions } = {}) {
  const {
    runtime,
    route,
    back,
    forward,
    slot,
    main,
    profileKey,
    renderModule,
    model,
    group,
  } = useWorkbench();
  const layout = useLayout(!!studio);
  const [navigation, sidebar, inspector] = layout.groups;
  const commands = useCommands();
  const { items, sources } = useAttention();
  const [dialog, show] = useState<Dialog>();
  const [error, setError] = useState("");
  const trigger = useRef<HTMLElement | null>(null);
  const toast = runtime.toast();
  function open(next: Dialog) {
    trigger.current = document.activeElement as HTMLElement;
    show(next);
  }
  function close() {
    show(undefined);
  }
  useEffect(() => {
    if (!dialog && trigger.current) {
      trigger.current.focus();
      trigger.current = null;
    }
  }, [dialog]);
  useEffect(() => {
    close();
    setError("");
  }, [profileKey, route.path]);
  useEffect(() => {
    if (!toast) return;
    const timeout = setTimeout(() => runtime.dismiss(), 3500);
    return () => clearTimeout(timeout);
  }, [runtime, toast]);
  useEffect(() => {
    function key(event: KeyboardEvent) {
      if (
        (studio && route.screen?.path.startsWith("settings")) ||
        event.defaultPrevented ||
        event.isComposing ||
        !(event.ctrlKey || event.metaKey) ||
        event.altKey ||
        event.shiftKey ||
        event.key.toLowerCase() !== "k"
      )
        return;
      event.preventDefault();
      if (!document.querySelector("dialog[open]")) open("palette");
    }
    window.addEventListener("keydown", key);
    return () => window.removeEventListener("keydown", key);
  }, [studio, route.screen]);
  const states = model.connections.states.getState();
  const servers = useServers();
  const recovering = group.serverIds.filter((id) => {
    const state = states[id];
    return (
      state?.profileId &&
      (state.status === "offline" || state.status === "connecting")
    );
  });
  const availability = JSON.stringify(
    group.serverIds.map((id) => [states[id]?.status, states[id]?.apis]),
  );
  const attention = "Attention center (" + items.length + ")";
  const tools = (
    <>
      <div className="toolbar-contributions">
        {slot("workspace.toolbar")}
        {commands.map(
          (c) =>
            c.icon && (
              <Boundary key={c.key + profileKey}>
                {renderModule(
                  c.owner,
                  <IconButton
                    label={c.title}
                    icon={c.icon}
                    onClick={async () => {
                      setError("");
                      try {
                        await c.run();
                      } catch {
                        setError(
                          c.title + " failed. Check access and try again.",
                        );
                      }
                    }}
                  />,
                )}
              </Boundary>
            ),
        )}
      </div>
      <Button
        aria-label={attention}
        aria-haspopup="dialog"
        title={attention}
        onClick={() => open("attention")}
        style={{
          minWidth: 30,
          minHeight: 30,
          justifyContent: "center",
        }}
      >
        <Bell aria-hidden />
        {items.length || null}
      </Button>
    </>
  );
  const settings = (
    <IconButton
      label="Layout settings"
      icon={Settings2}
      aria-haspopup="dialog"
      onClick={() => open("settings")}
    />
  );
  const notices = (
    <>
      {!!modules?.messages.length && (
        <div role="status">
          {modules.messages.map((message) => (
            <p key={message}>{message}</p>
          ))}
          {modules.reload && (
            <Button onClick={() => location.reload()}>Reload</Button>
          )}
        </div>
      )}
    </>
  );
  const content = (
    <>
      {recovering.length > 0 && (
        <div className="connection-notice" role="status">
          {recovering.map((id) => (
            <div className="line" key={id}>
              <span>{serverName(servers, id)} · Reconnecting…</span>
              <Button
                variant="outlined"
                disabled={states[id].status === "connecting"}
                onClick={() => void model.reconnect(id)}
              >
                Retry now
              </Button>
            </div>
          ))}
        </div>
      )}
      {error && <ValidationMessage>{error}</ValidationMessage>}
      {route.error ? (
        <Session empty>
          <EmptyState title={route.error}>
            {route.recovery?.map(
              ({
                name,
                context: { workspaceId, screen, serverId, params },
              }) => (
                <Link
                  className="item"
                  key={workspaceId}
                  workspaceId={workspaceId}
                  screen={screen}
                  serverId={serverId}
                  params={params}
                >
                  Open in {name}
                </Link>
              ),
            )}
            <Link screen="core.threads">Return to Threads</Link>
          </EmptyState>
        </Session>
      ) : (
        main
      )}
    </>
  );
  return (
    <>
      {sources}
      {studio ? (
        <Studio
          {...studio}
          layout={layout}
          notices={notices}
          search={() => open("palette")}
          tools={tools}
        >
          {content}
        </Studio>
      ) : (
        <WorkspaceShell
          panels={layout.panels}
          navigationKey={route.path}
          title={route.screen?.title ?? route.error ?? route.context.screen}
          back={back}
          forward={forward}
          action={
            <div
              className="line"
              style={{ marginLeft: "auto", gap: "var(--tb-space-2)" }}
            >
              {tools}
              <IconButton
                label="Command palette"
                icon={Search}
                aria-keyshortcuts="Control+k Meta+k"
                aria-haspopup="dialog"
                onClick={() => open("palette")}
              />
              {settings}
            </div>
          }
          sidebar={
            <>
              <Servers />
              {notices}
              {navigation.content}
              {!!items.length && (
                <Button className="item" onClick={() => open("attention")}>
                  <Bell aria-hidden /> Needs attention · {items.length}
                </Button>
              )}
              {sidebar.content}
            </>
          }
          inspector={inspector.content}
        >
          {content}
        </WorkspaceShell>
      )}
      {dialog === "palette" && (
        <Palette key={profileKey + availability} close={close} />
      )}
      {dialog === "settings" && <Settings layout={layout} close={close} />}
      {dialog === "attention" && <Attention items={items} close={close} />}
      {toast && <Toast key={toast.key}>{toast.message}</Toast>}
    </>
  );
}
