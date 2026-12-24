import type { Meta, StoryObj } from "@storybook/react-vite";
import { Play, Search, Square, X } from "lucide-react";
import { Button, IconButton, SendButton } from "@tariboy/design-system";
import { Catalog } from "./catalog";

const meta = {
  title: "Components/Button",
  component: Button,
  args: {
    variant: "action",
    children: "Save changes",
    disabled: false,
    active: false,
    danger: false,
  },
  argTypes: {
    variant: { control: "select", options: ["plain", "outlined", "action"] },
  },
  decorators: [
    (Story) => (
      <Catalog
        title="Buttons"
        description="Use a primary button for the next step, an outline for secondary actions and a label for every icon button."
      >
        <div className="samples">
          <Story />
        </div>
      </Catalog>
    ),
  ],
} satisfies Meta<typeof Button>;
export default meta;
type Story = StoryObj<typeof meta>;
export const Playground: Story = {};
export const Variants: Story = {
  render: () => (
    <>
      <Button variant="action">Save changes</Button>
      <Button variant="outlined">
        <Play />
        Run now
      </Button>
      <Button variant="action" disabled>
        Create agent
      </Button>
      <Button variant="action" danger>
        Remove agent
      </Button>
      <Button variant="outlined" active>
        Selected
      </Button>
    </>
  ),
};
export const Icons: Story = {
  render: () => (
    <>
      <IconButton icon={Search} label="Search threads" />
      <IconButton icon={X} label="Close" disabled />
      <SendButton label="Send message" />
      <SendButton label="Send message" disabled />
      <IconButton variant="halt" icon={Square} label="Stop iteration" />
    </>
  ),
};
