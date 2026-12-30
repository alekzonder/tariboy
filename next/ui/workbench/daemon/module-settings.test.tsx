import { operations } from "../../features/operations";
import { cleanup, fireEvent, render, waitFor } from "@testing-library/react";
import { afterEach, expect, test, vi } from "vitest";
import { RpcError, type RpcClient } from "@tariboy/client";
import { createScenario } from "../../playground/scenarios";
import { Provider } from "../../runtime/provider";
import { createRegistry } from "../../runtime/registry";
import { createWorkspaces } from "../../runtime/workspaces";
import { Workbench } from "../shell";
import { core } from "../preferences";

HTMLDialogElement.prototype.showModal = function () {
  this.open = true;
};
HTMLDialogElement.prototype.close = function () {
  this.open = false;
};
afterEach(() => {
  cleanup();
  history.replaceState(null, "", "/");
});

function setup(version = "1.18.0") {
  const registry = createRegistry();
  registry.register(core);
  registry.register(operations);
  const source = createScenario("studio");
  const calls = vi.fn(async (id: string, method: string, params: unknown) => {
    if (method === "core.module.restart") return {};
    if (
      method !== "daemon.module-settings" &&
      method !== "daemon.configure-module"
    )
      throw new Error(method);
    const value =
      method === "daemon.configure-module"
        ? (params as { changes: Record<string, string> }).changes[
            "sources.restrict_directory"
          ]
        : "true";
    return {
      instance: id,
      modules: [
        {
          name: "library",
          enabled: true,
          unavailable: false,
          revision: "1",
          fields: [
            {
              type: "boolean",
              key: "sources.restrict_directory",
              label: "Restrict directory sources",
              hint: "Use the Library folder",
              value,
            },
          ],
        },
      ],
    };
  });
  const model = createWorkspaces({
    ...source,
    apis: () => ({ core: version }),
    client(id) {
      const client = source.client(id);
      return {
        ...client,
        call: ((method, params, ...rest) => {
          if (
            [
              "daemon.module-settings",
              "daemon.configure-module",
              "core.module.restart",
            ].includes(method)
          )
            return calls(id, method, params);
          return client.call(method, params, ...rest);
        }) as RpcClient["call"],
      };
    },
  });
  history.replaceState(null, "", "/w/default/s/A/settings/modules/library");
  const view = render(
    <Provider runtime={registry} workspaces={model}>
      <Workbench studio={{ namespace: "stories" }} />
    </Provider>,
  );
  return { view, calls };
}

test("module search keeps independent server drafts through jump, save and restart", async () => {
  const { view, calls } = setup();
  await view.findByLabelText("Restrict directory sources");
  const search = view.getByRole("searchbox", { name: "Search settings" });
  fireEvent.change(search, {
    target: { value: "library sources.restrict_directory" },
  });
  expect(view.getByText("1 result in Default / Studio A")).toBeTruthy();
  fireEvent.click(view.getByLabelText("All settings"));
  await view.findByText("2 results in all settings");
  const fields = view.getAllByLabelText(
    "Restrict directory sources",
  ) as HTMLInputElement[];
  fireEvent.click(fields[1]);
  expect(fields[0].checked).toBe(true);
  fireEvent.click(
    view.getAllByRole("button", {
      name: "Show Restrict directory sources in Library",
    })[1],
  );
  expect(location.pathname).toBe("/w/default/s/B/settings/modules/library");
  const field = view.getByLabelText(
    "Restrict directory sources",
  ) as HTMLInputElement;
  expect(field.checked).toBe(false);
  expect(document.activeElement).toBe(field);
  const click = (name: string) =>
    fireEvent.click(view.getByRole("button", { name }));
  click("Review changes");
  expect(view.getByRole("dialog").textContent).toContain("Studio B");
  click("Save changes");
  await view.findByRole("button", { name: "Restart Library" });
  expect(calls).toHaveBeenCalledWith("B", "daemon.configure-module", {
    name: "library",
    instance: "B",
    revision: "1",
    changes: { "sources.restrict_directory": "false" },
  });
  click("Restart Library");
  await waitFor(() =>
    expect(calls).toHaveBeenCalledWith("B", "core.module.restart", {
      name: "library",
    }),
  );
});

test("revoked operator access removes cached fields and does not expose server errors", async () => {
  const { view, calls } = setup();
  fireEvent.click(await view.findByLabelText("Restrict directory sources"));
  fireEvent.click(view.getByRole("button", { name: "Review changes" }));
  calls.mockRejectedValueOnce(new RpcError(-32003, "private"));
  fireEvent.click(view.getByRole("button", { name: "Save changes" }));
  await waitFor(() =>
    expect(view.queryByLabelText("Restrict directory sources")).toBeNull(),
  );
  expect(view.container.textContent).not.toContain("private");
});

test("older servers do not receive module settings requests", async () => {
  const { view, calls } = setup("1.17.0");
  await view.findByText(/Core API 1.18 or later/);
  expect(calls).not.toHaveBeenCalled();
  expect(view.queryByText("Modules")).toBeNull();
});

test("a conflict holds the draft for explicit refresh and review", async () => {
  const { view, calls } = setup();
  const field = (await view.findByLabelText(
    "Restrict directory sources",
  )) as HTMLInputElement;
  const button = (name: string) =>
    view.getByRole("button", { name }) as HTMLButtonElement;
  fireEvent.click(field);
  fireEvent.click(button("Review changes"));
  calls.mockRejectedValueOnce(new RpcError(-32001, "private"));
  fireEvent.click(button("Save changes"));
  await view.findByText(/Refresh settings and review/);
  expect(field.checked).toBe(false);
  expect(button("Review changes").disabled).toBe(true);
  fireEvent.click(button("Refresh module settings"));
  await waitFor(() => expect(button("Review changes").disabled).toBe(false));
  expect(field.checked).toBe(false);
  expect(view.container.textContent).not.toContain("private");
});

test("server selection retains the module and never transfers edits", async () => {
  const { view } = setup();
  const pick = (name: string) => {
    fireEvent.click(view.getByRole("button", { name: /^Settings for:/ }));
    fireEvent.click(view.getByRole("option", { name }));
  };
  const checkbox = () =>
    view.findByLabelText(
      "Restrict directory sources",
    ) as Promise<HTMLInputElement>;
  fireEvent.click(await checkbox());
  pick("Default / Studio B");
  expect((await checkbox()).checked).toBe(true);
  expect(location.pathname).toBe("/w/default/s/B/settings/modules/library");
  pick("Default / Studio A");
  expect((await checkbox()).checked).toBe(false);
});

test("jumping to a clean remote result does not reload and blur the destination", async () => {
  const { view, calls } = setup();
  await view.findByLabelText("Restrict directory sources");
  fireEvent.change(view.getByRole("searchbox"), {
    target: { value: "Library" },
  });
  fireEvent.click(view.getByLabelText("All settings"));
  await view.findByText("2 results in all settings");
  fireEvent.click(
    view.getAllByRole("button", {
      name: "Show Restrict directory sources in Library",
    })[1],
  );
  expect(document.activeElement).toBe(
    view.getByLabelText("Restrict directory sources"),
  );
  expect(calls).toHaveBeenCalledTimes(2);
});

test("an in-flight save blocks further changes and keeps a failed draft", async () => {
  const { view, calls } = setup();
  const field = (await view.findByLabelText(
    "Restrict directory sources",
  )) as HTMLInputElement;
  fireEvent.click(field);
  fireEvent.click(view.getByRole("button", { name: "Review changes" }));
  const pending = Promise.withResolvers<never>();
  calls.mockReturnValueOnce(pending.promise);
  fireEvent.click(view.getByRole("button", { name: "Save changes" }));
  expect(field.disabled).toBe(true);
  expect(
    view.getByRole("button", { name: "Saving…" }).hasAttribute("disabled"),
  ).toBe(true);
  pending.reject(new RpcError(-32000, "private"));
  await view.findByText(/Changes were not saved/);
  expect(field.checked).toBe(false);
  expect(field.disabled).toBe(false);
  expect(view.queryByRole("dialog")).toBeNull();
  expect(view.container.textContent).not.toContain("private");
});
