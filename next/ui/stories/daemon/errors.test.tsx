import { cleanup, fireEvent, render } from "@testing-library/react";
import { afterEach, expect, test } from "vitest";
import { Example } from "./example";

afterEach(() => {
  cleanup();
  history.replaceState(null, "", "/");
});

test("checking permission again leaves settings locked and navigation available", async () => {
  const view = render(
    <Example screen="core.configuration" daemon={{ issue: "permission" }} />,
  );
  expect((await view.findByRole("alert")).textContent).toContain(
    "Operator access required",
  );
  expect(view.queryByLabelText("Data directory")).toBeNull();
  fireEvent.click(view.getByRole("button", { name: "Check access" }));
  expect(await view.findByText("Access is still restricted.")).toBeTruthy();
  fireEvent.click(view.getByRole("button", { name: "Back to threads" }));
  expect(await view.findByLabelText("Message")).toBeTruthy();
});

test("search counts only available fields and keeps the other server editable", async () => {
  const view = render(
    <Example
      screen="core.configuration"
      daemon={{ issue: "permission", query: "agent budget", all: true }}
    />,
  );
  expect(await view.findByText("1 result in all settings")).toBeTruthy();
  expect((await view.findByRole("alert")).textContent).toContain("Local");
  expect(view.getByLabelText("Agent budget (USD)").id).toMatch(/^B-/);
});

test("the validation summary jumps to the first invalid input from another section", () => {
  const view = render(
    <Example screen="core.configuration" daemon={{ issue: "invalid" }} />,
  );
  fireEvent.click(view.getByRole("button", { name: "Logging" }));
  fireEvent.click(view.getByRole("button", { name: "Fix errors in General" }));
  expect(document.activeElement).toBe(
    view.getByLabelText("Thread idle timeout"),
  );
});

test("retrying a timed out read loads the selected server", async () => {
  const view = render(
    <Example screen="core.configuration" daemon={{ issue: "timeout" }} />,
  );
  fireEvent.click(await view.findByRole("button", { name: "Try again" }));
  expect(await view.findByLabelText("Data directory")).toBeTruthy();
});

test("refreshing logs keeps the last entries and filters on failure", async () => {
  const view = render(
    <Example screen="core.logs" daemon={{ issue: "logs" }} />,
  );
  const row = "Thread resumed in /work/atlas";
  await view.findByText(row);
  fireEvent.change(view.getByLabelText("Search daemon logs"), {
    target: { value: "atlas" },
  });
  const refresh = view.getByRole("button", { name: "Refresh" });
  fireEvent.click(refresh);
  expect((await view.findByRole("alert")).textContent).toContain(
    "Couldn’t refresh logs",
  );
  expect(view.getByText(row)).toBeTruthy();
  fireEvent.click(refresh);
  await view.findByText(/1 matching entry.*Latest/);
  expect(view.queryByRole("alert")).toBeNull();
});
