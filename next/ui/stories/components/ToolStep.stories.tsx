import { ToolStep } from "@tariboy/design-system";
import { example } from "../examples";
export default {
  title: "Components/ToolStep",
  component: ToolStep,
  decorators: [example],
  args: {
    kind: "files",
    title: "Explored 2 files",
    text: "core/agent.go\ncore/agent_test.go",
    open: true,
  },
  argTypes: {
    kind: { control: "select", options: ["files", "edit", "command"] },
  },
};
export const Files = {};
export const Collapsed = { args: { open: false } };
export const Diff = {
  args: {
    kind: "edit",
    title: "Edited core/agent.go",
    text: "  cfg := agent.Config\n- timeout = 0\n+ timeout = cfg.Timeout",
  },
};
export const Command = {
  args: {
    kind: "command",
    title: "Ran go test ./core",
    text: "FAIL TestAgentPatch\nExpected 120 seconds, got 0",
  },
};
