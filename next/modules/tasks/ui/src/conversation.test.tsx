import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, test, vi } from "vitest";
import { Conversation } from "./conversation";

afterEach(cleanup);

const base = {
  draft: "",
  taskKey: "DEV-42",
  notes: [],
  agents: ["alice", "mira", "ben"],
  disabled: false,
  post: vi.fn().mockResolvedValue(["sam"]),
  setDraft: vi.fn(),
};

test("only direct mentions grant access and unresolved names are reported", async () => {
  const draft = [
    "    @ben",
    "> @mira",
    "`@ben` @alice please check, @agent:alice. @customer @sam",
    "~~~",
    "@mira",
    "~~~",
  ].join("\n");
  const { rerender } = render(<Conversation {...base} draft={draft} />);
  expect(screen.getByText(/full history/).textContent).toContain("@alice");
  await userEvent.click(screen.getByRole("button", { name: "Post comment" }));
  expect(base.post).toHaveBeenCalledWith(draft);
  rerender(<Conversation {...base} />);
  expect(screen.getByText(/not notified/i).textContent).toContain("@sam");
  expect(base.setDraft).toHaveBeenCalledWith("");
});

test("blank and offline comments cannot be posted", () => {
  const { rerender } = render(<Conversation {...base} draft="  " />);
  const button = screen.getByRole("button", { name: "Post comment" });
  expect(button.hasAttribute("disabled")).toBe(true);
  rerender(<Conversation {...base} draft="Please check" disabled />);
  expect(button.hasAttribute("disabled")).toBe(true);
});

test("a failed post retains the draft and reports only confirmed outcomes", async () => {
  const setDraft = vi.fn();
  render(
    <Conversation
      {...base}
      draft="Please check"
      setDraft={setDraft}
      post={async () => undefined}
    />,
  );
  await userEvent.click(screen.getByRole("button", { name: "Post comment" }));
  expect(setDraft).not.toHaveBeenCalled();
  expect(screen.queryByText("Comment posted.")).toBeNull();
});
