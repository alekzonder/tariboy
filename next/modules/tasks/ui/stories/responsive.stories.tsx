import { Workspace } from "./workspace";
export default {
  title: "Tasks/08 Responsive",
  parameters: { layout: "fullscreen" },
};
export const Desktop = () => <Workspace />;
export const Tablet = {
  render: Desktop,
  globals: { viewport: { value: "tablet", isRotated: false } },
};
export const Mobile = {
  render: Desktop,
  globals: { viewport: { value: "mobile2", isRotated: false } },
};
export const MobileDetails = {
  render: () => <Workspace start="detail" />,
  globals: Mobile.globals,
};
