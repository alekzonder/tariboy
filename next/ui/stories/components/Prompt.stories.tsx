import { Prompt } from "@tariboy/design-system";
import { example } from "../examples";
export default {
  title: "Components/Prompt",
  component: Prompt,
  decorators: [example],
  args: { children: "Review the changes in the Next runtime." },
};
export const Message = {};
export const Multiline = {
  args: {
    children:
      "Check the repository.\n\nReport any regressions before changing files.",
  },
};
export const LongPath = {
  args: {
    children:
      "Inspect /home/agent/github/tariboy/next/internal/cli/remote/catalog.generated.go",
  },
};
