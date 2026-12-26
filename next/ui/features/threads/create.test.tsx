import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { afterEach, expect, test, vi } from "vitest";
import { Scenario } from "./threads.stories";

afterEach(cleanup);

function change(label: string, value: string) {
  fireEvent.change(screen.getByLabelText(label), { target: { value } });
}
const create = () => screen.getByRole("button", { name: "Create thread" });

test("createsOnSelectedServer", async () => {
  const reply = Promise.withResolvers<{ id: string }>();
  const createA = vi.fn();
  const createB = vi.fn(() => reply.promise);
  const send = vi.fn();
  const open = vi.fn();
  const inspect = vi.fn();
  render(
    <Scenario
      createA={createA}
      createB={createB}
      send={send}
      inspect={inspect}
      open={open}
    />,
  );
  change("Server", "B");
  expect(document.activeElement).toBe(screen.getByLabelText("Server"));
  change("Directory", "relative");
  fireEvent.click(create());
  expect(screen.getByRole("alert").textContent).toMatch(/absolute/i);
  expect(createB).not.toHaveBeenCalled();
  expect(inspect).not.toHaveBeenCalled();
  change("Directory", "/work");
  change("Title", "Audit");
  await screen.findByRole("option", { name: "Default" });
  expect(create().hasAttribute("disabled")).toBe(true);
  change("Permissions", "default");
  change("Model", "custom");
  fireEvent.blur(screen.getByLabelText("Model"));
  expect(screen.getByLabelText("Model").getAttribute("aria-busy")).toBe("true");
  expect(
    (screen.getByLabelText("Permissions") as HTMLSelectElement).value,
  ).toBe("default");
  change("Effort", "high");
  await waitFor(() => expect(create().hasAttribute("disabled")).toBe(false));
  expect(inspect).toHaveBeenLastCalledWith("B", {
    name: "opencode",
    mode: "session",
    cwd: "/work",
    model: "custom",
  });
  fireEvent.click(create());
  fireEvent.submit(screen.getByLabelText("Directory").closest("form")!);
  await waitFor(() => expect(createB).toHaveBeenCalledOnce());
  await waitFor(() => expect(create().getAttribute("aria-busy")).toBe("true"));
  expect(createB).toHaveBeenCalledWith({
    cwd: "/work",
    title: "Audit",
    harness: "opencode",
    model: "custom",
    effort: "high",
    permission_mode: "default",
  });
  expect(open).not.toHaveBeenCalled();
  await act(async () => reply.resolve({ id: "42" }));
  await waitFor(() =>
    expect(open).toHaveBeenCalledWith("core.thread", {
      serverId: "B",
      params: { id: "42" },
    }),
  );
  expect(createA).not.toHaveBeenCalled();
  expect(send).not.toHaveBeenCalled();
  expect(createB).toHaveBeenCalledOnce();
});

test("sameIdTwoServers", () => {
  const open = vi.fn();
  render(<Scenario list open={open} />);
  const rows = screen.getAllByRole("link", { name: /Audit/ });
  expect(rows).toHaveLength(2);
  fireEvent.click(rows[1]);
  expect(open).toHaveBeenCalledWith(
    "core.thread",
    expect.objectContaining({ serverId: "B", params: { id: "42" } }),
  );
});

test("late inspection from A cannot grant a choice on B", async () => {
  const late = Promise.withResolvers<string[]>();
  const inspect = vi.fn((id: string) =>
    id === "A" ? late.promise : ["default"],
  );
  render(<Scenario inspect={inspect} />);
  change("Directory", "/a");
  await waitFor(() => expect(inspect).toHaveBeenCalled());
  change("Server", "B");
  change("Directory", "/b");
  await screen.findByRole("option", { name: "Default" });
  await act(async () => late.resolve(["ask", "full-access"]));
  expect(screen.queryByRole("option", { name: "Full access" })).toBeNull();
  expect(create().hasAttribute("disabled")).toBe(true);
});

test("ask is suggested and a server rejection keeps the form", async () => {
  const createA = vi
    .fn()
    .mockRejectedValue(new Error("Directory does not exist"));
  render(<Scenario createA={createA} />);
  change("Directory", "/missing");
  await screen.findByRole("option", { name: "Ask for approval" });
  fireEvent.click(create());
  await screen.findByText("Directory does not exist");
  expect(screen.getByDisplayValue("/missing")).toBeTruthy();
  expect(createA).toHaveBeenCalledWith({
    cwd: "/missing",
    harness: "codex",
    permission_mode: "ask",
  });
});

test("offline B leaves A visible", () => {
  render(<Scenario list offline />);
  expect(screen.getByRole("alert").textContent).toMatch(/B.*offline/i);
  expect(screen.getAllByRole("link", { name: /Audit/ })).toHaveLength(1);
});

test("empty workspace", () => {
  render(<Scenario list empty />);
  expect(screen.getByRole("heading", { name: "No threads yet" })).toBeTruthy();
});

test("leaving a pending form does not redirect a later screen", async () => {
  const open = vi.fn();
  const reply = Promise.withResolvers<{ id: string }>();
  const createA = vi.fn(() => reply.promise);
  const view = render(<Scenario createA={createA} open={open} />);
  change("Directory", "/work");
  await screen.findByRole("option", { name: "Ask for approval" });
  fireEvent.click(create());
  await waitFor(() => expect(createA).toHaveBeenCalledOnce());
  view.unmount();
  await act(async () => reply.resolve({ id: "42" }));
  expect(open).not.toHaveBeenCalled();
});

test("a new model cannot silently replace an unsupported permission", async () => {
  const inspect = vi.fn((_id: string, params: { model?: string }) =>
    params.model ? ["ask", "default"] : ["ask", "read-only"],
  );
  render(<Scenario inspect={inspect} />);
  change("Directory", "/work");
  await screen.findByRole("option", { name: "Read only" });
  change("Permissions", "read-only");
  change("Model", "other");
  fireEvent.blur(screen.getByLabelText("Model"));
  await screen.findByRole("option", { name: "Default" });
  expect(screen.getByDisplayValue("Choose permissions")).toBeTruthy();
  expect(create().hasAttribute("disabled")).toBe(true);
});

test("unavailable server is disabled for creation", () => {
  render(<Scenario offline />);
  expect(
    screen
      .getByRole("option", { name: /Studio B.*Unavailable/ })
      .hasAttribute("disabled"),
  ).toBe(true);
});

test("adding the first server activates the open form", async () => {
  const view = render(<Scenario members={[]} />);
  expect(screen.queryByLabelText("Server")).toBeNull();
  view.rerender(<Scenario members={["B"]} />);
  expect(await screen.findByDisplayValue("opencode")).toBeTruthy();
  expect(screen.getByDisplayValue("Studio B")).toBeTruthy();
});

test("removing the pending target resets the form and ignores its reply", async () => {
  const open = vi.fn();
  const reply = Promise.withResolvers<{ id: string }>();
  const createB = vi.fn(() => reply.promise);
  const view = render(<Scenario open={open} createB={createB} />);
  change("Server", "B");
  change("Directory", "/studio-b");
  await screen.findByRole("option", { name: "Default" });
  change("Permissions", "default");
  fireEvent.click(create());
  await waitFor(() => expect(createB).toHaveBeenCalledOnce());
  view.rerender(<Scenario members={["A"]} open={open} createB={createB} />);
  await act(async () => reply.resolve({ id: "42" }));
  expect(open).not.toHaveBeenCalled();
  expect(await screen.findByDisplayValue("codex")).toBeTruthy();
  expect(screen.getByDisplayValue("Studio A")).toBeTruthy();
  expect(screen.queryByDisplayValue("/studio-b")).toBeNull();
});

test("an offline target cannot submit an inspected form", async () => {
  const createB = vi.fn();
  const view = render(<Scenario createB={createB} />);
  change("Server", "B");
  change("Directory", "/work");
  await screen.findByRole("option", { name: "Default" });
  change("Permissions", "default");
  expect(create().hasAttribute("disabled")).toBe(false);
  view.rerender(<Scenario createB={createB} offline />);
  await act(async () => {
    fireEvent.submit(create().closest("form")!);
  });
  expect(createB).not.toHaveBeenCalled();
  expect(create().hasAttribute("disabled")).toBe(true);
});

test("a failed refresh cannot reuse cached inspection permissions", async () => {
  const createA = vi.fn();
  const inspect = vi
    .fn()
    .mockResolvedValueOnce(["ask"])
    .mockResolvedValueOnce(["default"])
    .mockRejectedValue(new Error("Inspection unavailable"));
  render(<Scenario createA={createA} inspect={inspect} />);
  change("Directory", "/work");
  await screen.findByRole("option", { name: "Ask for approval" });
  change("Model", "other");
  fireEvent.blur(screen.getByLabelText("Model"));
  await screen.findByRole("option", { name: "Default" });
  change("Model", "");
  fireEvent.blur(screen.getByLabelText("Model"));
  await screen.findByText("Inspection unavailable");
  await act(async () => {
    fireEvent.submit(create().closest("form")!);
  });
  expect(createA).not.toHaveBeenCalled();
  expect(create().hasAttribute("disabled")).toBe(true);
});

test("removing a harness inspects the visible replacement", async () => {
  const inspect = vi.fn();
  const view = render(
    <Scenario inspect={inspect} harnesses={["codex", "opencode"]} />,
  );
  await screen.findByRole("option", { name: "opencode" });
  change("Harness", "opencode");
  change("Directory", "/work");
  await screen.findByRole("option", { name: "Ask for approval" });
  view.rerender(<Scenario inspect={inspect} harnesses={["codex"]} />);
  await screen.findByDisplayValue("codex");
  await waitFor(() =>
    expect(inspect).toHaveBeenLastCalledWith(
      "A",
      expect.objectContaining({ name: "codex" }),
    ),
  );
});

test("choosing another harness uses its own default and restores the original on return", async () => {
  render(
    <Scenario
      harnesses={["codex", "opencode"]}
      inspect={(_, params) =>
        params.name === "codex" ? ["ask", "read-only"] : ["default", "ask"]
      }
    />,
  );
  change("Directory", "/work");
  await screen.findByRole("option", { name: "Read only" });
  change("Permissions", "read-only");
  change("Harness", "opencode");
  await screen.findByRole("option", { name: "Default" });
  expect(screen.getByDisplayValue("Ask for approval")).toBeTruthy();
  expect(create().hasAttribute("disabled")).toBe(false);
  change("Harness", "codex");
  await screen.findByDisplayValue("Read only");
});

test("partial edits preserve the existing mode, harness options and title", async () => {
  const { changedSettings } = await import("./settings");
  const values = new FormData();
  values.set("model", "untouched");
  values.set("effort", "");
  values.set("permission_mode", "read-only");
  const thread = {
    id: "42",
    title: "Audit",
    cwd: "/work",
    harness: "codex",
    effort: "high",
    model: "standard",
    permission_mode: "read-only",
    harness_options: { cache: true },
    history: "",
    resume: "",
    status: "new",
    created_at: "",
    updated_at: "",
  };
  expect(changedSettings(thread, values, new Set(["effort"]))).toEqual({
    id: "42",
    effort: "",
  });
});

test("server options display human names but submit IDs, with unavailable choices disabled", async () => {
  const { Select } = await import("@tariboy/design-system");
  render(
    <Select
      aria-label="Server"
      options={[
        { value: "A", label: "Studio A" },
        { value: "B", label: "Studio B", disabled: true },
      ]}
    />,
  );
  expect(screen.getByDisplayValue<HTMLSelectElement>("Studio A").value).toBe(
    "A",
  );
  expect(
    screen.getByRole("option", { name: "Studio B" }).hasAttribute("disabled"),
  ).toBe(true);
});
