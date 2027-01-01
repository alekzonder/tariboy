import { TasksDemo } from "./demo";

export default {
  title: "Tasks/01 Concepts/A Queue Ledger",
  parameters: { layout: "fullscreen" },
  render: () => <TasksDemo concept="A" />,
};
export const Desktop = {};
export const Tablet = {
  globals: { viewport: { value: "tablet", isRotated: false } },
};
export const Mobile = {
  globals: { viewport: { value: "mobile2", isRotated: false } },
};
