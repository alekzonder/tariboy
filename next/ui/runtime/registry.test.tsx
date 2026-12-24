import { createRegistry } from "./registry";
import userEvent from "@testing-library/user-event";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
} from "@testing-library/react";
import { afterEach, expect, test, vi } from "vitest";
import {
  Link,
  Slot,
  useNavigation,
  useWorkspaceContext,
  type UiModule,
} from "@tariboy/ui-sdk";
import { threads } from "../features/threads";
import { Workbench } from "../workbench/shell";
import { Provider } from "./provider";

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  history.replaceState(null, "", "/");
});

function row(id: string): UiModule {
  return {
    id,
    activate({ slots }) {
      slots.register("sidebar.sections", {
        id: "row",
        order: 2,
        component: () => id,
      });
    },
  };
}

test("ordersAndDisposes", () => {
  const runtime = createRegistry();
  const ids = () =>
    runtime.widgets("sidebar.sections").map((widget) => widget.id);
  runtime.register(row("b"));
  const remove = runtime.register(row("a"));
  expect(ids()).toEqual(["a.row", "b.row"]);
  expect(() => runtime.register(row("a"))).toThrow();
  remove();
  expect(ids()).toEqual(["b.row"]);
  runtime.register(row("a"));
  remove();
  expect(ids()).toEqual(["a.row", "b.row"]);
});

test("rolls back a failed activation and rejects stale registrations", () => {
  const runtime = createRegistry();
  const seen: string[] = [];
  runtime.subscribe(() => {
    for (const widget of runtime.widgets("sidebar.sections"))
      seen.push(widget.id);
  });
  let late: () => void;
  expect(() =>
    runtime.register({
      id: "a",
      activate(ctx) {
        late = () => row("a").activate(ctx);
        late();
        ctx.screens.register({
          id: "board",
          path: "board",
          scope: "workspace",
          component: () => null,
        });
        throw new Error("failed");
      },
    }),
  ).toThrow("failed");
  expect(seen).toEqual([]);
  expect(() => late()).toThrow();
  expect(runtime.widgets("sidebar.sections")).toEqual([]);
  expect(runtime.screens()).toEqual([]);
  runtime.register(row("a"));
});

function start() {
  const runtime = createRegistry();
  runtime.register(threads);
  render(
    <Provider runtime={runtime} serverIds={["agent-g", "agent-h"]}>
      <Workbench />
    </Provider>,
  );
  return runtime;
}

test("a missing slot is dormant until its owner is mounted", () => {
  const runtime = start();
  const stop = vi.fn();
  act(() => {
    runtime.register({
      id: "extra",
      activate({ slots }) {
        slots.register("tasks.details", {
          id: "row",
          component: () => "Extra",
        });
      },
    });
  });
  expect(screen.queryByText("Extra")).toBeNull();
  expect(screen.queryByLabelText("Toggle inspector")).toBeNull();
  let dispose!: () => void;
  act(() => {
    dispose = runtime.register({
      id: "tasks",
      activate({ slots }) {
        slots.register("context.sections", {
          id: "details",
          when: (ctx) => ctx.screen === "core.threads",
          component: () => <Slot name="tasks.details" />,
        });
        return stop;
      },
    });
  });
  expect(screen.getByText("Extra")).toBeTruthy();
  fireEvent.click(screen.getByRole("link", { name: "New thread" }));
  expect(screen.queryByText("Extra")).toBeNull();
  fireEvent.click(screen.getByRole("link", { name: "Threads" }));
  expect(screen.getByText("Extra")).toBeTruthy();
  act(() => {
    dispose();
    dispose();
  });
  expect(stop).toHaveBeenCalledOnce();
  expect(screen.queryByLabelText("Toggle inspector")).toBeNull();
});

test("one crashing widget leaves its siblings and main screen usable", () => {
  vi.spyOn(console, "error").mockImplementation(() => {});
  const runtime = start();
  act(() => {
    runtime.register(row("healthy"));
    runtime.register({
      id: "broken",
      activate({ slots }) {
        slots.register("sidebar.sections", {
          id: "row",
          component: () => {
            throw new Error("private");
          },
        });
      },
    });
  });
  expect(screen.getByRole("alert").textContent).not.toContain("private");
  expect(screen.getByText("healthy")).toBeTruthy();
  expect(screen.getByRole("heading", { name: "No threads yet" })).toBeTruthy();
});

test("historyRoundTrip", async () => {
  const fetch = vi.spyOn(window, "fetch");
  const socket = vi.spyOn(window, "WebSocket");
  const open = vi.spyOn(window, "open").mockReturnValue(null);
  history.replaceState(null, "", "/w/default/m/tasks/board");
  const runtime = start();
  expect(
    screen.getByRole("heading", { name: "Module unavailable" }),
  ).toBeTruthy();
  function Board() {
    const nav = useNavigation();
    const params = { id: "DEV 42.1" };
    return (
      <>
        <Link screen="tasks.item" serverId="agent-g" params={params}>
          Details
        </Link>
        <button
          onClick={() =>
            nav.open("tasks.item", {
              serverId: "agent-g",
              params,
              target: "new",
            })
          }
        >
          New tab
        </button>
      </>
    );
  }
  act(() => {
    runtime.register({
      id: "tasks",
      activate({ screens }) {
        screens.register({
          id: "board",
          scope: "workspace",
          path: "board",
          component: Board,
        });
        screens.register({
          id: "item",
          scope: "server",
          path: "items/:id",
          component: () => JSON.stringify(useWorkspaceContext().resource),
        });
      },
    });
  });
  const link = screen.getByRole("link", { name: "Details" });
  const destination = "/w/default/s/agent-g/m/tasks/items/DEV%2042.1";
  expect(link.getAttribute("href")).toBe(destination);
  fireEvent.click(screen.getByText("New tab"));
  expect(open).toHaveBeenCalledWith(destination, "_blank", "noopener");
  fireEvent.click(link);
  expect(location.pathname).toBe(destination);
  const resource = JSON.stringify({
    serverId: "agent-g",
    type: "tasks.item",
    id: "DEV 42.1",
  });
  expect(screen.getByText(resource)).toBeTruthy();
  history.back();
  await screen.findByText("Details");
  history.forward();
  await screen.findByText(resource);
  for (const [path, title] of [
    ["s/missing/threads/123", "Unknown server"],
    ["m/tasks/unknown", "Screen not found"],
    ["threads/%", "Screen not found"],
    ["threads/new", "New thread"],
  ]) {
    history.pushState(null, "", "/w/default/" + path);
    window.dispatchEvent(new PopStateEvent("popstate"));
    await screen.findByRole("heading", { name: title });
  }
  expect(fetch).not.toHaveBeenCalled();
  expect(socket).not.toHaveBeenCalled();
});

test("mutually dependent slots stop at the repeated slot on each branch", () => {
  const runtime = start();
  let renders = 0;
  act(() => {
    runtime.register(row("healthy"));
    runtime.register({
      id: "a",
      activate({ slots }) {
        slots.register("sidebar.sections", {
          id: "row",
          component: () => {
            // Bound recursion even when cycle detection regresses.
            if (++renders > 2) return "Recursive slot";
            return <Slot name="b.details" />;
          },
        });
      },
    });
    runtime.register({
      id: "b",
      activate({ slots }) {
        slots.register("b.details", {
          id: "info",
          component: () => (
            <>
              <span>Details</span>
              <Slot name="sidebar.sections" />
            </>
          ),
        });
      },
    });
  });
  expect(screen.queryByText("Recursive slot")).toBeNull();
  expect(screen.getAllByText("Details")).toHaveLength(1);
  expect(screen.getAllByText("healthy")).toHaveLength(1);
});

test.each([true, false])(
  "literal routes win with dynamic route first = %s",
  (dynamicFirst) => {
    const runtime = start();
    act(() => {
      runtime.register({
        id: "tasks",
        activate({ screens, slots }) {
          const paths = ["items/:id", "items/new"];
          for (const path of dynamicFirst ? paths : paths.reverse()) {
            screens.register({
              id: path.endsWith("new") ? "new" : "item",
              path,
              scope: "workspace",
              component: () => path,
            });
          }
          slots.register("sidebar.sections", {
            id: "create",
            component: () => <Link screen="tasks.new">Create item</Link>,
          });
        },
      });
    });
    fireEvent.click(screen.getByText("Create item"));
    expect(screen.queryByText("items/new")).toBeTruthy();
  },
);

test("equivalent patterns conflict only within one module and scope", () => {
  const runtime = createRegistry();
  for (const id of ["a", "b"]) {
    runtime.register({
      id,
      activate({ screens }) {
        const item = { id: "item", path: "items/:id", component: () => null };
        screens.register({ ...item, scope: "server" });
        screens.register({ ...item, id: "board", scope: "workspace" });
        expect(() =>
          screens.register({
            ...item,
            id: "alias",
            path: "items/:key",
            scope: "server",
          }),
        ).toThrow();
      },
    });
  }
});

test("a failed screen retries for the same resource ID on another server", () => {
  vi.spyOn(console, "error").mockImplementation(() => {});
  history.replaceState(null, "", "/w/default/s/agent-g/m/tasks/items/42");
  const runtime = start();
  act(() => {
    runtime.register({
      id: "tasks",
      activate({ screens, slots }) {
        screens.register({
          id: "item",
          scope: "server",
          path: "items/:id",
          component: () => {
            const { serverId, params } = useWorkspaceContext();
            if (serverId === "agent-g") throw new Error("offline");
            return serverId + "/" + params.id;
          },
        });
        slots.register("sidebar.sections", {
          id: "other",
          component: () => (
            <Link screen="tasks.item" serverId="agent-h" params={{ id: "42" }}>
              Other server
            </Link>
          ),
        });
      },
    });
  });
  expect(screen.getByRole("alert")).toBeTruthy();
  fireEvent.click(screen.getByText("Other server"));
  expect(screen.queryByText("agent-h/42")).toBeTruthy();
});

test.each([true, false])(
  "320px Inspector keyboard navigation restores focus, Inspector remains = %s",
  async (remains) => {
    vi.stubGlobal("innerWidth", 320);
    vi.stubGlobal("matchMedia", (query: string) => ({
      matches: query === "(max-width:760px)" && window.innerWidth <= 760,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
    }));
    const user = userEvent.setup();
    const runtime = start();
    act(() => {
      runtime.register({
        id: "tasks",
        activate({ slots }) {
          slots.register("context.sections", {
            id: "next",
            when: (ctx) => remains || ctx.screen === "core.threads",
            component: () => <Link screen="core.newThread">Start thread</Link>,
          });
        },
      });
    });
    const trigger = screen.getByLabelText("Toggle inspector");
    trigger.focus();
    await user.keyboard("{Enter}");
    await user.tab();
    await user.tab();
    expect(document.activeElement).toBe(screen.getByText("Start thread"));
    await user.keyboard("{Enter}");
    const heading = screen.getByRole("heading", { name: "New thread" });
    expect(heading.closest("[inert]")).toBeNull();
    expect(screen.queryByLabelText("Inspector")).toBeNull();
    expect(document.activeElement).toBe(
      remains ? trigger : screen.getByLabelText("Toggle sidebar"),
    );
  },
);
