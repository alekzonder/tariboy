import { Combobox } from "@tariboy/design-system";
import { fieldExample } from "../examples";
export default {
  title: "Components/Combobox",
  component: Combobox,
  decorators: [fieldExample],
  args: {
    suggestions: ["GPT-5.4", "GPT-5.3 Codex"],
    placeholder: "Choose or type a model",
    disabled: false,
  },
  parameters: {
    description: "Native suggestions allow a custom value.",
    field: "Model",
  },
};
export const Model = {};
export const CustomValue = { args: { defaultValue: "custom-model" } };
export const Effort = {
  parameters: { field: "Effort" },
  args: { suggestions: ["Low", "Medium", "High"], defaultValue: "Medium" },
};
export const Disabled = { args: { disabled: true } };
