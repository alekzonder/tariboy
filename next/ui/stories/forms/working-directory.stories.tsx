import type { StoryObj } from "@storybook/react-vite";
import Workspace from "../../mockup/workspace";
export default { title: "Forms/Working directory", component: Workspace };
type Story = StoryObj<typeof Workspace>;
export const ChooseFolder: Story = {
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(
      canvas.getByRole("button", { name: /^Working directory / }),
    );
  },
};
export const InvalidPath: Story = {
  play: async (context) => {
    await ChooseFolder.play!(context);
    const input = context.canvas.getByLabelText("Directory path");
    await context.userEvent.clear(input);
    await context.userEvent.type(input, "project");
  },
};
