import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, test, vi } from "vitest";
import { Composer } from "@tariboy/design-system";

test("the public Composer submits on Enter and keeps Shift+Enter for new lines", async () => {
  const submit = vi.fn();
  const user = userEvent.setup();
  render(
    <Composer
      label="Message"
      value="Hello"
      placeholder=""
      change={() => {}}
      submit={submit}
    >
      <button>Send</button>
    </Composer>,
  );
  await user.click(screen.getByRole("textbox", { name: "Message" }));
  await user.keyboard("{Shift>}{Enter}{/Shift}");
  expect(submit).not.toHaveBeenCalled();
  await user.keyboard("{Enter}");
  expect(submit).toHaveBeenCalledOnce();
});
