import { createCoreClient } from "@tariboy/core-client";
import { createScenario } from "./scenarios";
import { afterEach, expect, test, vi } from "vitest";
import {
  cleanup,
  fireEvent,
  waitFor,
  render,
  screen,
  within,
} from "@testing-library/react";
import { Playground } from "./controls";

afterEach(() => {
  cleanup();
  sessionStorage.clear();
  vi.unstubAllGlobals();
});

function preview(scenario = "studio") {
  history.replaceState(
    null,
    "",
    "/playground?scenario=" + scenario + "&view=preview",
  );
  render(<Playground />);
}

test("starts in a project, sends once and switches views without losing the conversation", async () => {
  const request = vi.fn();
  vi.stubGlobal("fetch", request);
  vi.stubGlobal("WebSocket", request);
  preview();
  await screen.findByRole("heading", { name: "What are we working on?" });
  fireEvent.click(
    await screen.findByRole("button", {
      name: /tariboy-store.*Studio B/,
    }),
  );
  const input = screen.getByLabelText("Message");
  fireEvent.change(input, { target: { value: "Review the release notes" } });
  await waitFor(() =>
    expect(
      screen.getByRole<HTMLButtonElement>("button", {
        name: "Start thread and send",
      }).disabled,
    ).toBe(false),
  );
  fireEvent.keyDown(input, { key: "Enter" });
  await screen.findByText(/Checking/);
  expect(location.pathname).toContain("/s/B/threads/");
  expect(
    within(screen.getByRole("region", { name: "Conversation" })).getAllByText(
      "Review the release notes",
      { selector: ".bubble" },
    ),
  ).toHaveLength(1);
  fireEvent.click(screen.getByRole("button", { name: "Playground" }));
  fireEvent.click(screen.getByRole("button", { name: /^View:/ }));
  fireEvent.click(screen.getByRole("option", { name: "Current" }));
  await screen.findByText("Review the release notes", { selector: ".bubble" });
  expect(request).not.toHaveBeenCalled();
});
test("existing fixtures keep both server targets distinct in the new rail", async () => {
  preview("multiple-servers");
  const rail = await screen.findByRole("navigation", {
    name: "Recent threads",
  });
  const rows = await within(rail).findAllByRole("link");
  expect(rows).toHaveLength(2);
  expect(within(rail).getByRole("link", { name: /Studio A/ })).toBeTruthy();
  fireEvent.click(within(rail).getByRole("link", { name: /Studio B/ }));
  await screen.findByLabelText("Message");
  expect(location.pathname).toContain("/s/B/threads/1");
});

test("returning to the preview restores the selected seed, reset starts over", async () => {
  preview();
  fireEvent.click(
    await screen.findByRole("link", { name: /Fix image validation/ }),
  );
  await screen.findByText(/The builder now reports/);
  cleanup();
  preview();
  await screen.findByText(/The builder now reports/);
  fireEvent.click(screen.getByRole("button", { name: "Playground" }));
  fireEvent.click(screen.getByRole("button", { name: "Reset" }));
  await screen.findByRole("heading", { name: "What are we working on?" });
});

test("open a directory and explicitly start an empty Claude session", async () => {
  Object.assign(HTMLDialogElement.prototype, {
    showModal(this: HTMLDialogElement) {
      this.open = true;
    },
    close(this: HTMLDialogElement) {
      this.open = false;
    },
  });
  preview();
  fireEvent.click(
    await screen.findByRole("button", { name: "Open directory" }),
  );
  fireEvent.change(screen.getByLabelText("Directory"), {
    target: { value: "repo" },
  });
  expect(
    screen.getByRole<HTMLButtonElement>("button", { name: "Use directory" })
      .disabled,
  ).toBe(true);
  fireEvent.change(screen.getByLabelText("Directory"), {
    target: { value: "/work/repo" },
  });
  fireEvent.click(screen.getByRole("button", { name: "Use directory" }));
  fireEvent.click(screen.getByRole("button", { name: /^Harness:/ }));
  fireEvent.click(screen.getByRole("option", { name: "Claude Code" }));
  await waitFor(() =>
    expect(
      screen.getByRole<HTMLButtonElement>("button", {
        name: "Create empty thread",
      }).disabled,
    ).toBe(false),
  );
  fireEvent.click(screen.getByRole("button", { name: "Create empty thread" }));
  await screen.findByText(/Studio A · \/work\/repo/);
  expect(screen.getByText("Claude Code")).toBeTruthy();
  expect(screen.queryByText(/Ready to publish/)).toBeNull();
});

test("page and search are bounded before SDK decoding on each server", async () => {
  const scenario = createScenario("hundred-threads");
  try {
    for (const { id } of scenario.servers) {
      const client = createCoreClient(scenario.client(id)).core.thread;
      const first = await client.page({ limit: 20 });
      expect(first.items).toHaveLength(20);
      expect(first.total).toBe(50);
      expect((await client.page({ limit: 20, offset: 40 })).items).toHaveLength(
        10,
      );
      expect((await client.page({ query: "Checklist 50" })).items?.[0].id).toBe(
        "50",
      );
    }
  } finally {
    scenario.reset();
  }
});
