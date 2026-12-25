import { useState, type ReactNode } from "react";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { afterEach, expect, test, vi } from "vitest";
import {
  DataProvider,
  WorkspaceProvider,
  type DataHost,
} from "@tariboy/ui-sdk";
import { Launch } from "./launch";
import { SessionSettings } from "./session";

afterEach(cleanup);

const project = { server: "Studio", serverId: "A", cwd: "/project" };
const thread = {
  id: "42",
  harness: "local",
  cwd: project.cwd,
  permission_mode: "ask",
  status: "new",
  history: "",
  resume: "",
  created_at: "",
  updated_at: "",
};

function setup(node: ReactNode) {
  const mutate = vi.fn(async () => ({ id: "42" }));
  const inspect = vi.fn(({ name, model }: { name: string; model: string }) => ({
    Harness: name,
    Mode: "session",
    Installed: true,
    Fields: {
      model: { Values: ["standard"] },
      effort: { Values: ["high"] },
      permission_mode: {
        Values:
          name === "local" && !model ? ["ask", "read-only"] : ["full-access"],
      },
    },
  }));
  const host = {
    servers: () => [
      { id: "A", name: "Studio", mode: "local", url: "http://localhost" },
    ],
    connection: () => ({ status: "connected", apis: {}, profileId: "first" }),
    usePreference: (_owner: string, _key: string, initial: unknown) =>
      useState(initial),
    useRead: (
      { method }: { method: string },
      params: Parameters<typeof inspect>[0],
      target: { serverId: string },
    ) => {
      if (!target.serverId) return { isLoading: false, error: null };
      if (params.model === "invalid")
        return {
          data: undefined,
          error: new Error("Invalid model"),
          isLoading: false,
        };
      return {
        data:
          method === "core.harness.list"
            ? [
                { Harness: "absent", Installed: false, Modes: ["session"] },
                { Harness: "exec", Installed: true, Modes: ["exec"] },
                ...["local", "remote"].map((Harness) => ({
                  Harness,
                  Installed: true,
                  Modes: ["session"],
                })),
              ]
            : inspect(params),
        error: null,
        isLoading: false,
      };
    },
    useMutation: () => ({ mutate, isPending: false, error: null }),
  } as unknown as DataHost;
  render(
    <WorkspaceProvider
      value={{
        workspace: {
          workspaceId: "default",
          screen: "core.newThread",
          params: {},
        },
        navigation: { href: () => "#", open: vi.fn() },
        slot: () => null,
      }}
    >
      <DataProvider value={host}>{node}</DataProvider>
    </WorkspaceProvider>,
  );
  return { mutate, inspect };
}

const button = (name: string | RegExp) =>
  screen.getByRole<HTMLButtonElement>("button", { name });
function choose(label: string, name: string) {
  fireEvent.click(button(new RegExp("^" + label + ":")));
  fireEvent.click(screen.getByRole("option", { name }));
}

test("launch inspects only installed session harnesses and never assumes elevated access", async () => {
  const launch = vi.fn();
  const { mutate, inspect } = setup(
    <Launch projects={[project]} launch={launch} errors={[]} loading={false} />,
  );
  const create = () => button("Create empty thread");
  await waitFor(() => expect(create().disabled).toBe(false));
  expect(inspect).toHaveBeenLastCalledWith({
    name: "local",
    cwd: project.cwd,
    mode: "session",
    model: "",
  });
  choose("Effort", "High");
  choose("Model", "standard");
  await waitFor(() =>
    expect(inspect).toHaveBeenLastCalledWith(
      expect.objectContaining({ model: "standard" }),
    ),
  );
  expect(create().disabled).toBe(true);
  choose("Permissions", "Full access");
  expect(create().disabled).toBe(false);
  choose("Harness", "Remote");
  await waitFor(() =>
    expect(inspect).toHaveBeenLastCalledWith(
      expect.objectContaining({ name: "remote", model: "" }),
    ),
  );
  expect(create().disabled).toBe(true);
  choose("Permissions", "Full access");
  fireEvent.click(create());
  await waitFor(() => expect(launch).toHaveBeenCalledWith("A", "42", ""));
  expect(mutate).toHaveBeenCalledWith({
    harness: "remote",
    cwd: project.cwd,
    permission_mode: "full-access",
  });
});

test("loaded sessions cannot edit or unload during a turn", () => {
  const { inspect } = setup(
    <SessionSettings
      thread={{
        ...thread,
        run_id: "run",
        request_id: "turn",
        session_id: "session",
      }}
      serverId="A"
      server="Studio"
      close={vi.fn()}
    />,
  );
  expect(button("Unload session").disabled).toBe(true);
  expect(button(/^Harness:/).disabled).toBe(true);
  expect(button(/^Model:/).disabled).toBe(true);
  expect(inspect).not.toHaveBeenCalled();
});

test("custom settings remain editable after a model inspection fails", async () => {
  const { mutate } = setup(
    <Launch
      projects={[project]}
      launch={vi.fn()}
      errors={[]}
      loading={false}
    />,
  );
  function custom(label: string, value: string) {
    fireEvent.click(button(new RegExp("^" + label + ":")));
    const filter = screen.getByLabelText("Filter " + label.toLowerCase());
    fireEvent.change(filter, { target: { value } });
    fireEvent.keyDown(filter, { key: "Enter" });
  }
  custom("Model", "invalid");
  expect(screen.getByText("Invalid model")).toBeTruthy();
  expect(button("Create empty thread").disabled).toBe(true);
  custom("Model", "custom-v2");
  custom("Effort", "tuned");
  choose("Permissions", "Full access");
  fireEvent.click(button("Create empty thread"));
  await waitFor(() =>
    expect(mutate).toHaveBeenCalledWith(
      expect.objectContaining({ model: "custom-v2", effort: "tuned" }),
    ),
  );
});

test("resumed sessions lock the project and harness and save only changed fields", async () => {
  const close = vi.fn();
  const { mutate } = setup(
    <SessionSettings
      thread={{ ...thread, session_id: "session" }}
      serverId="A"
      server="Studio"
      close={close}
    />,
  );
  expect(screen.queryByLabelText("Directory")).toBeNull();
  expect(button(/^Harness:/).disabled).toBe(true);
  expect(button("Save changes").disabled).toBe(true);
  await waitFor(() => expect(button(/^Effort:/).disabled).toBe(false));
  choose("Effort", "High");
  fireEvent.click(button("Save changes"));
  await waitFor(() => expect(close).toHaveBeenCalledOnce());
  expect(mutate).toHaveBeenCalledWith({ id: "42", effort: "high" });
});
