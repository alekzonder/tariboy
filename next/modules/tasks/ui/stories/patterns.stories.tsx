import { Workspace } from "./workspace";
export default {
  title: "Tasks/04 Patterns",
  parameters: { layout: "fullscreen" },
};
export const Filters = () => <Workspace start="filters" />;
export const Pagination = () => <Workspace start="more" />;
export const FirstQueue = () => <Workspace start="noQueues" />;
export const EmptyQueue = () => <Workspace start="empty" />;
export const NoMatches = () => <Workspace start="filtered" />;
export const Loading = () => <Workspace start="loading" />;
export const Saving = () => <Workspace start="saving" />;
