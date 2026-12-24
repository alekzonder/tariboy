import type { StoryObj } from "@storybook/react-vite";
import { useState } from "react";
import { Settings } from "../mockup/agent-settings";
import { initialActivity } from "../mockup/agent-data";
import { Button } from "@tariboy/design-system";
import { Catalog } from "./catalog";
export default { title: "Forms/Agent settings", component: Settings };
function Example({ create, run }: { create?: boolean; run?: boolean }) {
  const [open, set] = useState(true);
  const [config, save] = useState(
    create ? undefined : initialActivity[0].config,
  );
  return (
    <Catalog title="Agent settings">
      <div className="samples">
        <Button variant="outlined" onClick={() => set(true)}>
          {config ? "Edit settings" : "New agent"}
        </Button>
      </div>
      {open && (
        <Settings
          initial={config}
          run={run}
          taken={create ? ["developer"] : []}
          close={() => set(false)}
          save={(cfg) => {
            save(cfg);
            set(false);
          }}
        />
      )}
    </Catalog>
  );
}
export const Create = () => <Example create />;
export const Edit = () => <Example />;
export const AutomaticRuns = () => <Example run />;
type Story = StoryObj;
export const DuplicateName: Story = {
  render: Create,
  play: async ({ canvas, userEvent }) => {
    await userEvent.type(canvas.getByLabelText("Name"), "developer");
  },
};
export const Access: Story = {
  render: Edit,
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(canvas.getByText("Basics"));
    await userEvent.click(canvas.getByText("Model", { selector: "summary" }));
    await userEvent.click(canvas.getByText("Access", { selector: "summary" }));
  },
};
