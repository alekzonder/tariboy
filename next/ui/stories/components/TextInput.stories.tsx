import { TextInput } from "@tariboy/design-system";
import { fieldExample } from "../examples";
export default {
  title: "Components/TextInput",
  component: TextInput,
  decorators: [fieldExample],
  args: { placeholder: "Agent name", disabled: false, required: true },
  parameters: {
    description: "Single-line input for names, paths and capabilities.",
    field: "Name",
  },
};
export const Empty = {};
export const Filled = { args: { defaultValue: "developer" } };
export const WorkingDirectory = {
  parameters: { field: "Working directory" },
  args: { defaultValue: "/home/agent/github/tariboy/next" },
};
export const Capabilities = {
  parameters: { field: "Capabilities" },
  args: { defaultValue: "mail", placeholder: "Capabilities" },
};
export const Disabled = { args: { disabled: true, defaultValue: "developer" } };
