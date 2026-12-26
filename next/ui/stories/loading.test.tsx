import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, expect, test } from "vitest";
import { Button, Choice, SendButton, Skeleton } from "@tariboy/design-system";
afterEach(cleanup);
test("busy actions keep their accessible name and block repeat activation", () => {
  render(
    <>
      <Button busy>Save</Button>
      <SendButton busy label="Send" />
      <Choice
        label="Model"
        value="native"
        options={["native"]}
        change={() => {}}
        busy
      />
    </>,
  );
  for (const name of ["Save", "Send", "Model: native"]) {
    const button = screen.getByRole<HTMLButtonElement>("button", { name });
    expect(button.disabled).toBe(true);
    expect(button.getAttribute("aria-busy")).toBe("true");
    expect(button.querySelectorAll('svg[aria-hidden="true"]')).toHaveLength(1);
  }
});
test("first reads announce a single status for all rows", () => {
  render(<Skeleton label="Loading threads" rows={3} />);
  expect(
    screen.getByRole("status", { name: "Loading threads" }).childElementCount,
  ).toBe(3);
});
