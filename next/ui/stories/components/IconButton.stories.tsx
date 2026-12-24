import { IconButton } from "@tariboy/design-system";
import { Search, Square, X } from "lucide-react";
import { example } from "../examples";
export default {
  title: "Components/IconButton",
  component: IconButton,
  decorators: [example],
  args: {
    label: "Search threads",
    icon: Search,
    disabled: false,
    active: false,
  },
};
export const Default = {};
export const Active = { args: { active: true } };
export const Close = { args: { label: "Close", icon: X } };
export const Disabled = { args: { disabled: true } };
export const StopIteration = {
  args: { variant: "halt", icon: Square, label: "Stop iteration" },
};
