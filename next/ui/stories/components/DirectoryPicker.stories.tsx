import { DirectoryPicker } from "@tariboy/design-system";
import { useState } from "react";
import { example } from "../examples";
export default {
  title: "Components/DirectoryPicker",
  component: DirectoryPicker,
  decorators: [example],
  parameters: {
    description: "Choose a recent folder or enter an absolute path.",
    field: "",
  },
};
export function RecentFolders() {
  const folders = [
    "/home/agent/github/tariboy/next",
    "/home/agent/github/tariboy-store",
  ];
  const [cwd, change] = useState(folders[0]);
  return (
    <DirectoryPicker
      home="/home/agent"
      cwd={cwd}
      folders={folders}
      change={change}
    />
  );
}
