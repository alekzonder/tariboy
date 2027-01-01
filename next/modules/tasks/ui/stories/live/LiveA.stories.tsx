import { LiveTasks } from "./scenario";

export default {
  title: "Tasks Live/01 Concepts/A Queue Ledger",
  parameters: { layout: "fullscreen" },
  render: () => <LiveTasks concept="A" />,
};
export const Desktop = {};
export const Tablet = {
  globals: { viewport: { value: "tablet", isRotated: false } },
};
export const Mobile = {
  globals: { viewport: { value: "mobile2", isRotated: false } },
};
