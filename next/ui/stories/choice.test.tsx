import { expect, test, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import { Choice } from "@tariboy/design-system";
test("custom values can be submitted from the keyboard", () => {
  const change = vi.fn();
  render(
    <Choice
      custom
      label="Model"
      value="default"
      options={["default"]}
      change={change}
    />,
  );
  fireEvent.click(screen.getByRole("button"));
  const input = screen.getByLabelText("Filter model");
  fireEvent.change(input, { target: { value: "  new-model " } });
  fireEvent.keyDown(input, { key: "Enter" });
  expect(change).toHaveBeenCalledWith("new-model");
});

test("allows a shorter custom model even when suggestions match its prefix", () => {
  const change = vi.fn();
  const view = render(
    <Choice
      custom
      label="Custom model"
      value="gpt-5.4"
      options={["gpt-5.4"]}
      change={change}
    />,
  );
  fireEvent.click(view.getByRole("button", { name: "Custom model: gpt-5.4" }));
  fireEvent.change(view.getByLabelText("Filter custom model"), {
    target: { value: "gpt-5" },
  });
  fireEvent.click(view.getByRole("option", { name: "Use “gpt-5”" }));
  expect(change).toHaveBeenCalledWith("gpt-5");
});
