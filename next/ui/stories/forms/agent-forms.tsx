import type { StoryObj } from "@storybook/react-vite";
import Workspace from "../../mockup/workspace";

type Story = StoryObj<typeof Workspace>;

// Open the actual mockup via its controls so examples exercise the same paths.
export function agentPanel(path: string[], agent = 0): Story {
  return {
    render: () => <Workspace initialPage="Agents" initialIndex={agent} />,
    play: async ({ canvas, userEvent }) => {
      await userEvent.click(canvas.getByRole("button", { name: "Actions" }));
      for (const name of path)
        await userEvent.click(await canvas.findByRole("button", { name }));
    },
  };
}
