import { SearchInput } from "@tariboy/design-system";
import { example } from "../examples";
export default {
  title: "Components/SearchInput",
  component: SearchInput,
  decorators: [example],
  args: {
    "aria-label": "Search threads",
    placeholder: "Search threads",
    disabled: false,
  },
  parameters: { description: "Search threads by title.", field: "" },
};
export const Empty = {};
export const Query = { args: { defaultValue: "Permissions" } };
export const Disabled = { args: { disabled: true } };
