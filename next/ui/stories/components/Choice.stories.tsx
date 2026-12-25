import { useState } from "react";
import { Choice } from "@tariboy/design-system";
import { Layers } from "lucide-react";
import { example } from "../examples";
export default {
  title: "Components/Choice",
  component: Choice,
  decorators: [example],
};
export function FilterModels() {
  const [model, change] = useState("GPT-5.4");
  return (
    <Choice
      custom
      label="Model"
      value={model}
      change={change}
      options={["GPT-5.4", "GPT-5.4 mini", "GPT-5.3 Codex"]}
    />
  );
}
export function Workspace() {
  const [workspace, change] = useState("Default");
  return (
    <Choice
      label="Workspace"
      className="workspace-switch"
      value={workspace}
      change={change}
      options={["Default", "Release", "Documentation"]}
    >
      <Layers aria-hidden />
    </Choice>
  );
}
export function Disabled() {
  return (
    <Choice
      label="Effort"
      value="High"
      options={["Low", "Medium", "High"]}
      change={() => {}}
      disabled
    />
  );
}
