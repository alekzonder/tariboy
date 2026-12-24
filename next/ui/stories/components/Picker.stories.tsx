import { Picker, HarnessMark } from "@tariboy/design-system";
import { Settings2 } from "lucide-react";
import { useState } from "react";
import { example } from "../examples";
export default {
  title: "Components/Picker",
  component: Picker,
  decorators: [example],
};
function Pick({ label, options }: { label: string; options: string[] }) {
  const [value, set] = useState(options[0]);
  return (
    <Picker label={label} options={options} value={value} change={set}>
      {label === "Harness" ? (
        <HarnessMark name={value} />
      ) : label === "Permissions" ? (
        <Settings2 />
      ) : null}
    </Picker>
  );
}
export const Harness = () => (
  <Pick label="Harness" options={["Codex", "Claude Code", "OpenCode"]} />
);
export const Model = () => (
  <Pick label="Model" options={["GPT-5.4", "GPT-5.3 Codex"]} />
);
export const Effort = () => (
  <Pick label="Effort" options={["Low", "Medium", "High"]} />
);
export const Permissions = () => (
  <Pick label="Permissions" options={["Default", "Read only", "Full access"]} />
);
