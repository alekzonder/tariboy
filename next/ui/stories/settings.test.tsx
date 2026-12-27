import { cleanup, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, test } from "vitest";
import { Create } from "./settings.stories";
afterEach(cleanup);

test("agent creation and editing use the selected harness's models and retain effort", async () => {
  Object.assign(HTMLDialogElement.prototype, {
    showModal(this: HTMLDialogElement) {
      this.open = true;
    },
    close(this: HTMLDialogElement) {
      this.open = false;
    },
  });
  const user = userEvent.setup();
  render(<Create />);
  const select = (name: string) =>
    within(screen.getByRole("dialog")).getByRole("combobox", {
      name,
    }) as HTMLSelectElement;
  await user.type(screen.getByLabelText("Name"), "tester");
  const choice = (name: string) =>
    within(screen.getByRole("dialog")).getByRole("button", { name });
  await user.click(choice("Model: GPT-5.4"));
  await user.type(screen.getByLabelText("Filter model"), "5.3{Enter}");
  expect(choice("Model: GPT-5.3 Codex")).toBeTruthy();
  await user.click(choice("Effort: Medium"));
  await user.keyboard("{ArrowDown}{Enter}");
  expect(choice("Effort: High")).toBeTruthy();
  await user.selectOptions(select("Harness"), "Claude Code");
  await user.click(choice("Model: Opus 4.6"));
  expect(screen.queryByRole("option", { name: "GPT-5.4" })).toBeNull();
  await user.click(screen.getByRole("option", { name: "Sonnet 4.6" }));
  await user.selectOptions(select("Harness"), "OpenCode");
  expect(choice("Model: Sonnet 4.6")).toBeTruthy();
  await user.click(screen.getByRole("button", { name: "Create agent" }));
  await user.click(screen.getByRole("button", { name: "Edit settings" }));
  expect(select("Harness").value).toBe("OpenCode");
  expect(choice("Model: Sonnet 4.6")).toBeTruthy();
  await user.click(choice("Effort: High"));
  await user.keyboard("{Escape}");
  expect(choice("Effort: High")).toBeTruthy();
  await user.click(choice("Model: Sonnet 4.6"));
  await user.type(screen.getByLabelText("Filter model"), "custom-id{Enter}");
  expect(choice("Model: custom-id")).toBeTruthy();
});
