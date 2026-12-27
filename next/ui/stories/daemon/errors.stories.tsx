import type { StoryObj } from "@storybook/react-vite";
import { Example } from "./example";

export default { title: "Mockup/Settings errors" };

export const AccessDenied = () => (
  <Example screen="core.configuration" daemon={{ issue: "permission" }} />
);
export const LoadTimeout = () => (
  <Example screen="core.configuration" daemon={{ issue: "timeout" }} />
);
export const PartialResults = () => (
  <Example
    screen="core.configuration"
    daemon={{ issue: "permission", query: "agent budget", all: true }}
  />
);
export const SaveFailed = () => (
  <Example
    screen="core.configuration"
    daemon={{ issue: "save", page: "Logging", review: true }}
  />
);
export const LogRefresh: StoryObj = {
  render: () => <Example screen="core.logs" daemon={{ issue: "logs" }} />,
  play: async ({ canvas, userEvent }) => {
    await canvas.findByText("Thread resumed in /work/atlas");
    await userEvent.click(canvas.getByRole("button", { name: "Refresh" }));
    await canvas.findByText("Couldn’t refresh logs");
  },
};
export const InvalidField = () => (
  <Example screen="core.configuration" daemon={{ issue: "invalid" }} />
);
