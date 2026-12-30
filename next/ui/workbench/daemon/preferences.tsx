import {
  type ReactNode,
  useContext,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";
import {
  ArrowLeft,
  BookOpen,
  Puzzle,
  ChevronRight,
  Layers,
  ListChecks,
  Monitor,
  Plug,
  ScrollText,
  Search,
  Server,
  Settings2,
  X,
} from "lucide-react";
import {
  Button,
  Checkbox,
  Choice,
  IconButton,
  ListItem,
  SearchInput,
  WorkspaceShell,
} from "@tariboy/design-system";
import { Link, serverName, useNavigation } from "@tariboy/ui-sdk";
import { useWorkbench } from "../../runtime/provider";
import { useLayout } from "../inspector";
import { Daemon, SettingsStart } from "./daemon";
import { useModuleSettings } from "./module-state";
import { moduleMatches, moduleTitle, Modules } from "./modules";
import { settingsFor } from "./state";
import { filterSections, matches, sections } from "./config";

const management = [
  ["core.connection", "Connection", Plug],
  ["core.daemon", "Daemon", Settings2],
  ["operations.server", "Operations", ListChecks],
  ["core.logs", "Logs", ScrollText],
] as const;

function useTargets() {
  const { group, model, route } = useWorkbench();
  const { servers, groups } = model.store.getState();
  const { screen, serverId } = route.context;
  const ui = screen === "core.interface" || screen === "core.createWorkspace";
  const options = [
    {
      label: "Interface",
      value: "interface",
      screen: "core.interface",
      workspaceId: group.id,
      serverId: undefined,
    },
    ...groups.flatMap((g) => [
      {
        label: g.name + " / Workspace",
        value: g.id,
        screen: "core.workspace",
        workspaceId: g.id,
        serverId: undefined,
      },
      ...g.serverIds.map((id) => ({
        label: g.name + " / " + serverName(servers, id),
        value: g.id + "/" + id,
        screen: serverId ? screen : "core.configuration",
        params:
          screen === "core.moduleSettings" ? route.context.params : undefined,
        workspaceId: g.id,
        serverId: id,
      })),
    ]),
  ];
  const selected = ui
    ? "interface"
    : serverId
      ? group.id + "/" + serverId
      : group.id;
  return { options, selected, ui, servers, groups };
}

export function Preferences({
  children,
  tools,
  returnTo,
}: {
  children: ReactNode;
  tools: ReactNode;
  returnTo: () => void;
}) {
  const scenario = useContext(SettingsStart);
  const { route, back, forward, group, slot, model } = useWorkbench();
  const { serverId, screen } = route.context;
  const { options, selected, ui, servers, groups } = useTargets();
  const nav = useNavigation();
  const [query, search] = useState(scenario.query ?? "");
  const [all, expand] = useState(!!scenario.all);
  const text = query.trim();
  const [active, highlight] = useState(scenario.page ?? "General");
  const [target, reveal] = useState<
    { name: string; field?: string } | undefined
  >(scenario.page ? { name: scenario.page } : undefined);
  const reader = useRef<HTMLDivElement>(null);
  const input = useRef<HTMLInputElement>(null);
  const positions = useRef(
    new Map<string, { top: number; section?: string }>(),
  );
  const config = screen === "core.configuration";
  const moduleName =
    screen === "core.moduleSettings" ? route.context.params.name : undefined;
  const results = text ? filterSections(text) : [];
  const layout = useLayout(true);
  const controls = (
    [
      ["sidebar", "Show sidebar"],
      ["inspector", "Show inspector when available"],
    ] as const
  ).filter(
    ([, label]) => (all || ui) && matches(text, label, "Interface", "Layout"),
  );
  const destinations = options.filter(
    (o) =>
      o.screen === "core.workspace" &&
      (all || o.value === selected) &&
      matches(text, o.label, "servers membership"),
  );
  const scope = servers
    .filter((s) => all || s.id === serverId)
    .filter((s) => groups.some((g) => g.serverIds.includes(s.id)))
    .map((s) => ({
      ...s,
      pages: management.filter(([, label]) =>
        matches(
          text,
          serverName(servers, s.id),
          label,
          label === "Daemon"
            ? "restart reload status"
            : label === "Connection"
              ? "server URL access"
              : "",
        ),
      ),
    }));
  const sources = useModuleSettings(scope);
  const local = serverId ? sources.get(serverId) : undefined;
  const modules = local?.store.getState().snapshot?.modules;
  const moduleResults = text
    ? [...sources.values()].flatMap(
        (source) => source.store.getState().snapshot?.modules ?? [],
      )
    : [];
  const stores = results.length
    ? scope.flatMap((s) => {
        const profile = model.connections.localProfile(s.id);
        return profile ? [settingsFor(profile.rpc).store] : [];
      })
    : [];
  const available = useSyncExternalStore(
    (notify) => {
      const unsubscribe = stores.map((store) => store.subscribe(notify));
      return () => unsubscribe.forEach((stop) => stop());
    },
    () => stores.filter((store) => store.getState().snapshot).length,
    () => 0,
  );
  const incomplete =
    (results.length > 0 && available < scope.length) ||
    moduleResults.some((m) => m.unavailable) ||
    [...sources.values()].some((s) => !s.store.getState().snapshot);
  const count =
    available * results.reduce((n, s) => n + s.fields.length, 0) +
    scope.reduce((n, s) => n + s.pages.length, 0) +
    moduleResults.reduce((n, m) => n + moduleMatches(m, text).length, 0) +
    controls.length +
    destinations.length;
  function clear() {
    search("");
    expand(false);
  }
  function connection(serverId: string, workspaceId: string) {
    clear();
    reveal(undefined);
    nav.open("core.connection", { serverId, workspaceId });
  }
  function jump(name: string, field?: string, id = serverId, module = false) {
    if (!id) return;
    const workspace = group.serverIds.includes(id)
      ? group
      : groups.find((g) => g.serverIds.includes(id));
    clear();
    reveal({ name, field });
    nav.open(module ? "core.moduleSettings" : "core.configuration", {
      params: module ? { name } : undefined,
      serverId: id,
      workspaceId: workspace?.id,
    });
  }
  function jumpModule(name: string, field?: string, id?: string) {
    jump(name, field, id, true);
  }
  function track() {
    const el = reader.current;
    if (!el || text) return;
    const top = el.scrollTop;
    const previous = positions.current.get(route.path);
    if (previous?.top === top && previous.section) {
      highlight(previous.section);
      return;
    }
    positions.current.set(route.path, { top });
    if (!config) return;
    const items = Array.from(
      el.querySelectorAll<HTMLElement>("[data-section]"),
    );
    const atBottom =
      el.scrollTop > 0 && el.scrollTop + el.clientHeight >= el.scrollHeight - 2;
    const current = atBottom
      ? items.at(-1)
      : items
          .filter(
            (item) =>
              item.getBoundingClientRect().top <=
              el.getBoundingClientRect().top + 42,
          )
          .at(-1);
    highlight(current?.dataset.section ?? "General");
  }
  useLayoutEffect(() => {
    const el = reader.current!;
    if (text) {
      el.scrollTop = 0;
      return;
    }
    if (target && moduleName) {
      el.scrollTop = 0;
      if (target.field)
        document
          .getElementById(serverId + "-" + moduleName + "-" + target.field)
          ?.focus();
      reveal(undefined);
      return;
    }
    if (target && config && !el.querySelector("[data-section]")) {
      highlight(target.name);
      const observer = new MutationObserver(() => {
        if (el.querySelector("[data-section]")) reveal({ ...target });
      });
      observer.observe(el, { childList: true, subtree: true });
      return () => observer.disconnect();
    }
    if (target && config) {
      document
        .getElementById("section-" + target.name)
        ?.scrollIntoView?.({ block: "start" });
      if (target.field) {
        const node = document.getElementById(serverId + "-" + target.field);
        const row = node?.closest<HTMLElement>(".daemon-row");
        row?.scrollIntoView?.({ block: "nearest" });
        (node?.matches(":disabled") ? row : node)?.focus({
          preventScroll: true,
        });
      }
      positions.current.set(route.path, {
        top: el.scrollTop,
        section: target.name,
      });
      reveal(undefined);
    } else el.scrollTop = positions.current.get(route.path)?.top ?? 0;
    track();
  }, [text, all, route.path, target]);
  useEffect(() => {
    function key(e: KeyboardEvent) {
      if (document.querySelector("dialog[open]")) return;
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "k") {
        e.preventDefault();
        input.current?.select();
      }
    }
    window.addEventListener("keydown", key);
    return () => window.removeEventListener("keydown", key);
  }, []);
  const Icon = ui ? Monitor : serverId ? Server : Layers;
  const rail = (
    <nav className="settings-rail" aria-label="Settings">
      <Choice
        label="Settings for"
        value={selected}
        options={options}
        change={(value) => {
          const option = options.find((o) => o.value === value)!;
          clear();
          reveal(undefined);
          nav.open(option.screen, option);
        }}
      >
        <Icon aria-hidden />
      </Choice>
      {serverId ? (
        <>
          <h2>Configuration</h2>
          {sections.map(({ name, icon: SectionIcon }) => (
            <ListItem
              key={name}
              active={!text && config && active === name}
              onClick={() => jump(name)}
            >
              <SectionIcon aria-hidden />
              {name}
            </ListItem>
          ))}
          {!!modules?.length && (
            <>
              <h2>Modules</h2>
              {modules.map(({ name }) => {
                const Icon =
                  name === "library"
                    ? BookOpen
                    : name === "ui"
                      ? Monitor
                      : Puzzle;
                return (
                  <ListItem
                    key={name}
                    active={!text && name === moduleName}
                    onClick={() => jumpModule(name)}
                  >
                    <Icon aria-hidden />
                    {moduleTitle(name)}
                  </ListItem>
                );
              })}
            </>
          )}
          <h2>Management</h2>
          {management.map(([id, label, PageIcon]) => (
            <Link
              className="item"
              key={id}
              screen={id}
              serverId={serverId}
              onClick={clear}
              aria-current={!text && screen === id ? "page" : undefined}
            >
              <PageIcon aria-hidden />
              {label}
            </Link>
          ))}
          {slot("settings.server")}
        </>
      ) : (
        <>
          <h2>Settings</h2>
          <Link
            className="item"
            screen="core.interface"
            onClick={clear}
            aria-current={ui ? "page" : undefined}
          >
            <Monitor aria-hidden />
            Interface
          </Link>
          <h2>Workspaces</h2>
          {groups.map((g) => (
            <Link
              className="item"
              key={g.id}
              screen="core.workspace"
              workspaceId={g.id}
              onClick={clear}
              aria-current={!ui && g.id === group.id ? "page" : undefined}
            >
              <Layers aria-hidden />
              <span>{g.name}</span>
            </Link>
          ))}
        </>
      )}
    </nav>
  );
  return (
    <div className="studio preferences daemon-settings">
      <WorkspaceShell
        title={serverId && !all ? serverName(servers, serverId) : "Settings"}
        back={back}
        forward={forward}
        navigationKey={route.path}
        sidebar={rail}
        action={
          <>
            <Button className="return-threads" onClick={returnTo}>
              <ArrowLeft aria-hidden />
              Back to threads
            </Button>
            {tools}
          </>
        }
      >
        <div className="settings-content">
          <div className="settings-finder">
            <div>
              <Search aria-hidden />
              <SearchInput
                ref={input}
                aria-label="Search settings"
                placeholder="Search settings"
                value={query}
                onChange={(e) => {
                  search(e.target.value);
                  if (!e.target.value) expand(false);
                }}
                onKeyDown={(e) => {
                  if (e.key === "Escape") {
                    e.preventDefault();
                    clear();
                  }
                }}
              />
              {query ? (
                <IconButton
                  icon={X}
                  label="Clear search"
                  onClick={() => {
                    clear();
                    input.current?.focus();
                  }}
                />
              ) : (
                <kbd>Ctrl K</kbd>
              )}
            </div>
            {text && (
              <Checkbox
                label="All settings"
                checked={all}
                onChange={(e) => expand(e.target.checked)}
              />
            )}
          </div>
          <div className="settings-reader" ref={reader} onScroll={track}>
            {text ? (
              <div className="matches">
                <h1 aria-live="polite">
                  {count
                    ? count +
                      (count === 1 ? " result" : " results") +
                      " in " +
                      (all
                        ? "all settings"
                        : options.find((o) => o.value === selected)?.label)
                    : incomplete
                      ? "Search incomplete"
                      : "No matching settings"}
                </h1>
                {!count && !incomplete && (
                  <p>
                    Try a shorter name or a configuration key
                    {all ? "." : ", or search all settings."}
                  </p>
                )}
                {!!controls.length && (
                  <div className="settings-list">
                    <h2>Interface · {group.name}</h2>
                    {controls.map(([panel, label]) => (
                      <Checkbox
                        key={panel}
                        label={label}
                        checked={layout.panels[panel]}
                        onChange={() => layout.panels.toggle(panel)}
                      />
                    ))}
                  </div>
                )}
                {destinations.map((o) => (
                  <Link
                    className="item"
                    key={o.value}
                    screen={o.screen}
                    workspaceId={o.workspaceId}
                    serverId={o.serverId}
                    onClick={clear}
                  >
                    {o.label}
                    <ChevronRight aria-hidden />
                  </Link>
                ))}
                {scope.map((s) => {
                  const workspace = group.serverIds.includes(s.id)
                    ? group
                    : groups.find((g) => g.serverIds.includes(s.id))!;
                  return (
                    <div key={s.id}>
                      {s.pages.map(([id, label, PageIcon]) => (
                        <Link
                          key={id}
                          className="item"
                          screen={id}
                          serverId={s.id}
                          workspaceId={workspace.id}
                          onClick={clear}
                        >
                          <PageIcon aria-hidden />
                          {serverName(servers, s.id)} / {label}
                          <ChevronRight aria-hidden />
                        </Link>
                      ))}
                      {!!results.length && (
                        <Daemon
                          connection={() => connection(s.id, workspace.id)}
                          id={s.id}
                          workspace={workspace.name}
                          jump={jump}
                          results={results}
                          global={all}
                        />
                      )}
                      <Modules
                        source={sources.get(s.id)}
                        address={s.url}
                        id={s.id}
                        workspace={workspace.name}
                        server={serverName(servers, s.id)}
                        query={text}
                        global={all}
                        serverHeading={all && !results.length}
                        jump={jumpModule}
                        connected={
                          model.connections.states.getState()[s.id]?.status ===
                          "connected"
                        }
                      />
                    </div>
                  );
                })}
              </div>
            ) : serverId && moduleName ? (
              <Modules
                key={serverId}
                source={local}
                address={servers.find((s) => s.id === serverId)?.url}
                id={serverId}
                name={moduleName}
                workspace={group.name}
                server={serverName(servers, serverId)}
                serverHeading
                jump={jumpModule}
                connected={
                  model.connections.states.getState()[serverId]?.status ===
                  "connected"
                }
              />
            ) : serverId &&
              ["core.configuration", "core.daemon", "core.logs"].includes(
                screen,
              ) ? (
              <Daemon
                key={serverId}
                connection={() => connection(serverId, group.id)}
                id={serverId}
                workspace={group.name}
                jump={jump}
                page={screen}
              />
            ) : (
              <>
                {serverId && (
                  <div className="server-context">
                    {group.name} / {serverName(servers, serverId)}
                  </div>
                )}
                {children}
              </>
            )}
          </div>
        </div>
      </WorkspaceShell>
    </div>
  );
}
