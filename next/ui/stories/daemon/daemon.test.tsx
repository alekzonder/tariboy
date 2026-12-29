import { cleanup, fireEvent, render } from "@testing-library/react";
import { afterEach, expect, test } from "vitest";
import { Example } from "./example";
import type { Scenario } from "./example";
function Daemon(scenario: Scenario) {
  return <Example daemon={scenario} screen="core.configuration" />;
}
afterEach(() => {
  cleanup();
  history.replaceState(null, "", "/");
});

test("edits survive navigation and invalid values block review until corrected", () => {
  const view = render(<Daemon />);
  const click = (name: string) =>
    fireEvent.click(view.getByRole("button", { name }));
  const edit = (value: string) =>
    fireEvent.change(view.getByLabelText("Thread idle timeout"), {
      target: { value },
    });
  edit("-1m");
  expect(view.getByRole("alert").textContent).toContain("15m");
  click("Logging");
  expect(
    view
      .getByRole("button", { name: "Review changes" })
      .hasAttribute("disabled"),
  ).toBe(true);
  click("General");
  edit("25m");
  expect(
    view
      .getByRole("button", { name: "Review changes" })
      .hasAttribute("disabled"),
  ).toBe(false);
  click("Discard");
  expect(view.getByLabelText("Thread idle timeout").getAttribute("value")).toBe(
    "15m",
  );
});

test("switching away from secure mode excludes inactive TLS edits", () => {
  const view = render(<Daemon page="Network" />);
  const button = (name: string) => view.getByRole("button", { name });
  const mode = view.getByLabelText("Access mode");
  fireEvent.change(mode, { target: { value: "secure" } });
  fireEvent.click(button("Sessions & TLS"));
  fireEvent.change(view.getByLabelText("Session idle timeout"), {
    target: { value: "bad" },
  });
  fireEvent.click(button("Network"));
  fireEvent.change(view.getByLabelText("Access mode"), {
    target: { value: "local" },
  });
  expect(view.container.textContent).not.toContain("Fix errors");
  expect(view.container.textContent).not.toContain("unsaved");
});

test("a draft stays with its server across workspaces and return to threads", async () => {
  const view = render(<Daemon />);
  const input = () =>
    view.getByLabelText("Thread idle timeout") as HTMLInputElement;
  const pick = (name: string) => {
    fireEvent.click(view.getByRole("button", { name: /^Settings for:/ }));
    fireEvent.click(view.getByRole("option", { name }));
  };
  fireEvent.change(input(), { target: { value: "42m" } });
  pick("Default / Studio B");
  expect(input().value).toBe("15m");
  fireEvent.change(input(), { target: { value: "30m" } });
  pick("Default / Studio A");
  expect(input().value).toBe("42m");
  pick("Release / Studio B");
  expect(input().value).toBe("30m");
  fireEvent.click(view.getByRole("button", { name: "Back to threads" }));
  await view.findByLabelText("Message");
  expect(location.pathname).toBe("/w/default/threads");
});

test("editing workspace membership keeps the selection open until Done", () => {
  const view = render(<Example screen="core.workspace" daemon={{}} />);
  const click = (name: string) =>
    fireEvent.click(view.getByRole("button", { name }));
  click("Edit membership");
  fireEvent.click(view.getByLabelText("Include Studio A"));
  expect(view.getByRole("button", { name: "Done" })).toBeTruthy();
  fireEvent.click(view.getByLabelText("Include Studio B"));
  click("Done");
  expect(view.queryByRole("link", { name: /Studio B/ })).toBeNull();
});

test("settings search edits in place, jumps to a field and clears a missing query", () => {
  const view = render(<Daemon />);
  const search = view.getByRole("searchbox", { name: "Search settings" });
  const find = (value: string) =>
    fireEvent.change(search, { target: { value } });
  expect(view.getByLabelText("Recording level")).toBeTruthy();
  find("logging.rotation.max_size");
  expect(view.queryByLabelText("Thread idle timeout")).toBeNull();
  const field = view.getByLabelText("Maximum file size");
  fireEvent.change(field, { target: { value: "42MB" } });
  fireEvent.click(
    view.getByRole("button", { name: "Show Maximum file size in Logging" }),
  );
  expect(view.getByLabelText("Maximum file size").getAttribute("value")).toBe(
    "42MB",
  );
  expect(view.getByLabelText("Thread idle timeout")).toBeTruthy();
  find("Unload idle threads");
  expect(view.getByLabelText("Thread idle timeout")).toBeTruthy();
  find("somethingmissing");
  expect(view.getByText("No matching settings")).toBeTruthy();
  fireEvent.keyDown(search, { key: "Escape" });
  expect(view.getByLabelText("Maximum file size").getAttribute("value")).toBe(
    "42MB",
  );
});

test("global search shows one editable result per server, including shared servers", () => {
  const view = render(<Daemon />);
  fireEvent.change(view.getByRole("searchbox", { name: "Search settings" }), {
    target: { value: "agent budget" },
  });
  fireEvent.click(view.getByLabelText("All settings"));
  const fields = view.getAllByLabelText("Agent budget (USD)");
  expect(fields).toHaveLength(2);
  fireEvent.change(fields[1], { target: { value: "75" } });
  expect(fields[0].getAttribute("value")).toBe("0");
  fireEvent.click(
    view.getAllByRole("button", {
      name: "Show Agent budget (USD) in AI proxy",
    })[1],
  );
  expect(view.getByLabelText("Agent budget (USD)").getAttribute("value")).toBe(
    "75",
  );
  expect(location.pathname).toContain("/s/B/");
});

test("search links to each connection once, without searching field values", () => {
  const view = render(<Daemon />);
  const find = (value: string) =>
    fireEvent.change(view.getByLabelText("Search settings"), {
      target: { value },
    });
  fireEvent.change(view.getByLabelText("Data directory"), {
    target: { value: "/unique-server-path" },
  });
  find("unique-server-path");
  expect(view.getByText("No matching settings")).toBeTruthy();
  find("connection");
  fireEvent.click(view.getByLabelText("All settings"));
  expect(view.getByText("2 results in all settings")).toBeTruthy();
  fireEvent.click(view.getByRole("link", { name: "Studio B / Connection" }));
  expect(location.pathname).toContain("/s/B/settings/connection");
});

test("daemon shows its source commit separately from the configuration revision", () => {
  const view = render(
    <Example screen="core.daemon" daemon={{ service: true }} />,
  );
  const commit = view.getByRole("link", { name: "01234567" });
  expect(commit.getAttribute("href")).toBe(
    "https://github.com/alekzonder/tariboy/commit/0123456789abcdef0123456789abcdef01234567",
  );
  expect(view.getByText(/tariboyd 0.929.1/).textContent).toContain(
    "source 01234567",
  );
});

test("daemon diagnostics are opt-in, searchable and saved for restart", async () => {
  Object.assign(HTMLDialogElement.prototype, {
    showModal(this: HTMLDialogElement) {
      this.open = true;
    },
    close(this: HTMLDialogElement) {
      this.open = false;
    },
  });
  const view = render(<Daemon />);
  const checkbox = (name: string) =>
    view.getByRole("checkbox", { name }) as HTMLInputElement;
  const select = (name: string) =>
    view.getByLabelText(name) as HTMLSelectElement;
  for (const name of [
    "Enable tracing",
    "Console logging",
    "Export traces via OTLP",
    "Export logs via OTLP",
  ]) {
    expect(checkbox(name).checked).toBe(false);
  }
  expect(select("Local diagnostic log level").value).toBe("debug");
  expect(select("Console output").value).toBe("stderr");
  expect(select("Console log level").value).toBe("warn");
  expect(select("OTLP log level").value).toBe("info");
  fireEvent.click(checkbox("Console logging"));
  fireEvent.change(select("Console output"), { target: { value: "stdout" } });
  fireEvent.change(view.getByLabelText("Search settings"), {
    target: { value: "tracing.enabled" },
  });
  fireEvent.click(checkbox("Enable tracing"));
  fireEvent.click(view.getByRole("button", { name: "Review changes" }));
  expect(view.getByRole("dialog").textContent).toContain("stderr → stdout");
  fireEvent.click(view.getByRole("button", { name: "Save changes" }));
  await view.findByText("Restart to apply saved changes.");
  expect(checkbox("Enable tracing").checked).toBe(true);
});
