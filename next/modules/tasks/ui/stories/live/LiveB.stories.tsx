import { LiveTasks } from "./scenario";

export default {
  title: "Tasks Live/01 Concepts/B Activity Stream",
  parameters: { layout: "fullscreen" },
  render: () => <LiveTasks concept="B" />,
};
export const Desktop = {};
export const Tablet = {
  globals: { viewport: { value: "tablet", isRotated: false } },
};
export const Mobile = {
  globals: { viewport: { value: "mobile2", isRotated: false } },
};
