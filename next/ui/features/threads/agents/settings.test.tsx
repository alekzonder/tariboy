import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { afterEach, expect, test, vi } from "vitest";
import { useSlotContext } from "@tariboy/ui-sdk";
import { Preview, existing } from "./settings.stories";

HTMLDialogElement.prototype.showModal = function () {
  this.open = true;
};
HTMLDialogElement.prototype.close = function () {
  this.open = false;
};
afterEach(cleanup);

const button = (name: string | RegExp) =>
  screen.getByRole<HTMLButtonElement>("button", { name });
function change(label: string, value: string) {
  fireEvent.change(screen.getByLabelText(label), { target: { value } });
}
async function pickModel() {
  await waitFor(() => expect(button(/^Model:/).disabled).toBe(false));
  fireEvent.click(button(/^Model:/));
  change("Filter model", "B");
  fireEvent.keyDown(screen.getByLabelText("Filter model"), { key: "Enter" });
  await waitFor(() => expect(button("Model: B").disabled).toBe(false));
}

test("rechecks model and effort", async () => {
  const late = Promise.withResolvers<string[]>();
  const inspect = vi.fn(async ({ cwd, model }) =>
    cwd === existing.cwd ? late.promise : model === "B" ? ["low"] : ["high"],
  );
  render(<Preview initial={existing} inspect={inspect} />);
  await waitFor(() =>
    expect(inspect).toHaveBeenCalledWith(
      expect.objectContaining({ model: "A" }),
    ),
  );
  change("Working directory", "/other");
  await pickModel();
  await act(async () => late.resolve(["high"]));
  expect(button("Model: B")).toBeTruthy();
  fireEvent.click(button(/^Effort:/));
  expect(screen.getByRole("option", { name: "Low" })).toBeTruthy();
  expect(screen.queryByRole("option", { name: "High" })).toBeNull();
  expect(screen.queryByLabelText("Filter effort")).toBeNull();
  fireEvent.keyDown(screen.getByRole("listbox"), { key: "Escape" });
  expect(document.activeElement).toBe(button(/^Effort:/));
  expect(screen.getByRole("dialog")).toBeTruthy();
});

test.each(["session", "exec", "tmux"])(
  "patch preserves grants in %s",
  async (execution_mode) => {
    const update = vi.fn();
    render(
      <Preview initial={{ ...existing, execution_mode }} update={update} />,
    );
    await pickModel();
    await waitFor(() => expect(button("Save changes").disabled).toBe(false));
    fireEvent.click(button("Save changes"));
    await waitFor(() =>
      expect(update).toHaveBeenCalledWith({ name: "developer", model: "B" }),
    );
  },
);

test("reviews MCP commands and sends only approved grants with the pinned digest", async () => {
  const update = vi.fn();
  render(<Preview initial={existing} update={update} />);
  await screen.findByText(/tool-server/);
  change("Image", "sha256:222");
  await screen.findByText(/new-server/);
  expect(screen.getByText(/reset/i)).toBeTruthy();
  expect(
    screen.getByRole<HTMLInputElement>("checkbox", { name: "mail" }).checked,
  ).toBe(false);
  fireEvent.click(screen.getByRole("checkbox", { name: "tasks" }));
  fireEvent.click(button("Save changes"));
  await waitFor(() =>
    expect(update).toHaveBeenCalledWith({
      name: "developer",
      image: "sha256:222",
      capabilities: ["tasks"],
    }),
  );
});

test("new agent keeps drafts on their server, pins the inspected image and opens the returned agent", async () => {
  const create = vi.fn();
  const open = vi.fn();
  render(<Preview create={create} open={open} />);
  change("Name", "private");
  change("Server", "B");
  expect(screen.getByLabelText<HTMLInputElement>("Name").value).toBe("");
  change("Name", "developer");
  change("Working directory", "/projects");
  await screen.findByText(/tool-server/);
  await waitFor(() => expect(button("Create agent").disabled).toBe(false));
  fireEvent.click(button("Create agent"));
  await waitFor(() =>
    expect(create).toHaveBeenCalledWith(
      expect.objectContaining({
        image: "sha256:111",
        name: "developer",
        execution_mode: "session",
      }),
    ),
  );
  expect(open).toHaveBeenCalledWith("core.agent", {
    serverId: "B",
    params: { name: "returned" },
  });
});

test("activity refresh cannot turn a model-only edit into a timeout or prompt change", async () => {
  const update = vi.fn();
  const view = render(<Preview initial={existing} update={update} />);
  await pickModel();
  view.rerender(
    <Preview
      initial={{
        ...existing,
        timeout_seconds: 500,
        capabilities: [],
        prompt: "Changed elsewhere",
      }}
      update={update}
    />,
  );
  fireEvent.click(button("Save changes"));
  await waitFor(() =>
    expect(update).toHaveBeenCalledWith({ name: "developer", model: "B" }),
  );
});

test("changing harness keeps a supported model and clears an unsupported inherited effort", async () => {
  const inspect = vi.fn(async ({ name }) =>
    name === "codex" ? ["high"] : ["low"],
  );
  render(
    <Preview initial={{ ...existing, effort: "high" }} inspect={inspect} />,
  );
  await waitFor(() => expect(button("Model: A").disabled).toBe(false));
  fireEvent.click(button(/^Harness:/));
  fireEvent.click(screen.getByRole("option", { name: "OpenCode" }));
  await waitFor(() => expect(button("Model: A").disabled).toBe(false));
  expect(button("Effort: Harness default")).toBeTruthy();
});

test("revoked grants on the same digest require review before replacing capabilities", async () => {
  const update = vi.fn();
  const view = render(<Preview initial={existing} update={update} />);
  const tasks = () => screen.getByRole("checkbox", { name: "tasks" });
  await screen.findByText(/tool-server/);
  fireEvent.click(tasks());
  await waitFor(() => expect(button("Save changes").disabled).toBe(false));
  view.rerender(
    <Preview initial={{ ...existing, capabilities: [] }} update={update} />,
  );
  expect(button("Save changes").disabled).toBe(true);
  expect(screen.getByText(/grants changed/i)).toBeTruthy();
  fireEvent.submit(button("Save changes").form!);
  expect(update).not.toHaveBeenCalled();
  fireEvent.click(button("Cancel"));
  fireEvent.click(button("Open settings"));
  expect(
    screen.getByRole<HTMLInputElement>("checkbox", { name: "mail" }).checked,
  ).toBe(false);
  fireEvent.click(tasks());
  await waitFor(() => expect(button("Save changes").disabled).toBe(false));
  fireEvent.click(button("Save changes"));
  await waitFor(() =>
    expect(update).toHaveBeenCalledWith({
      name: "developer",
      capabilities: ["tasks"],
    }),
  );
});

test("an unreadable pinned image permits only revocation of existing grants", async () => {
  const update = vi.fn();
  render(
    <Preview initial={{ ...existing, digest: "missing" }} update={update} />,
  );
  const mail = await screen.findByRole("checkbox", { name: "mail" });
  expect(screen.queryByRole("checkbox", { name: "tasks" })).toBeNull();
  expect(button("Save changes").disabled).toBe(true);
  fireEvent.click(mail);
  await waitFor(() => expect(button("Save changes").disabled).toBe(false));
  change("Instructions", "different");
  expect(button("Save changes").disabled).toBe(true);
  change("Instructions", "");
  fireEvent.click(button("Save changes"));
  await waitFor(() =>
    expect(update).toHaveBeenCalledWith({
      name: "developer",
      capabilities: [],
    }),
  );
});

test("settings extensions receive the saved agent and server only when editing", () => {
  function Extension() {
    const { serverId, agent } = useSlotContext("agent.settings.sections");
    return (
      <span>
        {serverId}/{agent}
      </span>
    );
  }
  const slot = vi.fn((name: string) =>
    name === "agent.settings.sections" ? <Extension /> : null,
  );
  const view = render(<Preview slot={slot} />);
  change("Name", existing.name);
  expect(slot).not.toHaveBeenCalledWith("agent.settings.sections");
  view.rerender(<Preview initial={existing} slot={slot} />);
  expect(screen.getByText("A/developer")).toBeTruthy();
});
