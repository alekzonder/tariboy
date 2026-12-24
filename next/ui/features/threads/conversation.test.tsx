import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
} from "@testing-library/react";
import { afterEach, expect, test } from "vitest";
import { Completed, Failed, Unknown } from "./conversation.stories";

afterEach(cleanup);

test("Enter sends after composition and preserves new input while awaiting the reply", async () => {
  render(<Completed />);
  await screen.findByText("Respond");
  const input = screen.getByLabelText("Message");
  function type(value: string) {
    fireEvent.change(input, { target: { value } });
  }
  type("check");
  fireEvent.keyDown(input, { key: "Enter", isComposing: true });
  fireEvent.keyDown(input, { key: "Enter", shiftKey: true });
  expect(screen.getByDisplayValue("check")).toBe(input);
  fireEvent.keyDown(input, { key: "Enter" });
  expect(screen.getByText("Sending…")).toBeTruthy();
  type("next draft");
  await act(async () => {});
  expect(screen.getByDisplayValue("next draft")).toBe(input);
  expect(screen.queryByText("Sending…")).toBeNull();
  expect(screen.getAllByText("check")).toHaveLength(1);
});

test("rejection allows editing without overwriting a new draft", async () => {
  render(<Failed />);
  await screen.findByText("Respond");
  const edit = screen.getByRole("button", { name: "Edit" });
  const input = screen.getByLabelText("Message");
  fireEvent.change(input, { target: { value: "another message" } });
  expect(edit.hasAttribute("disabled")).toBe(true);
  fireEvent.change(input, { target: { value: "" } });
  fireEvent.click(edit);
  expect(screen.getByDisplayValue("Try a follow-up")).toBe(
    document.activeElement,
  );
});

test("unknown delivery gives no immediate retry", async () => {
  render(<Unknown />);
  await screen.findByText("Respond");
  expect(screen.getByRole("alert").textContent).toContain(
    "Delivery status unknown",
  );
  expect(screen.queryByRole("button", { name: "Retry" })).toBeNull();
});
