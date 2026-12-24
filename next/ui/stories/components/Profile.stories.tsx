import { Profile } from "@tariboy/design-system";
import { example } from "../examples";
export default {
  title: "Components/Profile",
  component: Profile,
  decorators: [example],
  args: {
    title: "developer",
    tag: "latest",
    description: "Development tools and repository instructions.",
    rows: {
      Tag: "developer:latest",
      "Used by": "developer",
      Built: "Yesterday, 16:42",
    },
  },
};
export const AgentImage = {};
export const Unused = {
  args: {
    title: "docs",
    description: "Documentation and editing tools.",
    rows: { Tag: "docs:latest", "Used by": "None" },
  },
};
