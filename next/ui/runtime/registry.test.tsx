import { createRegistry } from "./registry";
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
    <Provider runtime={runtime} serverIds={["agent-g"]}>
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
    const params = { id: "DEV 42" };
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
  const destination = "/w/default/s/agent-g/m/tasks/items/DEV%2042";
  expect(link.getAttribute("href")).toBe(destination);
  fireEvent.click(screen.getByText("New tab"));
  expect(open).toHaveBeenCalledWith(destination, "_blank", "noopener");
  fireEvent.click(link);
  expect(location.pathname).toBe(destination);
  const resource = JSON.stringify({
    serverId: "agent-g",
    type: "tasks.item",
    id: "DEV 42",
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
