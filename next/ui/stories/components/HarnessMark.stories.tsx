import { HarnessMark } from "@tariboy/design-system";
import { example } from "../examples";
export default {
  title: "Components/HarnessMark",
  component: HarnessMark,
  decorators: [example],
  args: { name: "Codex" },
};
export const Codex = {};
export const ClaudeCode = { args: { name: "Claude Code" } };
export const OpenCode = { args: { name: "OpenCode" } };
