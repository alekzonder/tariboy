import { GoalPreview } from "./goal-preview";
import { Workspace } from "./workspace";
export default {
  title: "Tasks/07 User flows",
  parameters: { layout: "fullscreen" },
};
export const AssignWork = () => <Workspace start="assign" />;
export const InviteAgent = () => <Workspace start="mention" />;
export const ReviewCompletedSubtasks = () => <Workspace start="review" />;
export const ReopenAncestors = () => <Workspace start="reopen" />;
export const ResumeDelivery = () => <GoalPreview paused />;
