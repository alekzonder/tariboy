import { TasksDemo } from "./demo";

export default {
  title: "Tasks/01 Concepts/B Agent Lanes",
  parameters: { layout: "fullscreen" },
  render: () => <TasksDemo concept="B" />,
};
export const Desktop = {};
export const Tablet = {
  globals: { viewport: { value: "tablet", isRotated: false } },
};
export const Mobile = {
  globals: { viewport: { value: "mobile2", isRotated: false } },
};
