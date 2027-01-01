import { GoalPreview } from "./goal-preview";
import { Workspace } from "./workspace";
export default {
  title: "Tasks/06 Pages",
  parameters: { layout: "fullscreen" },
};
export const Queue = () => <Workspace />;
export const TaskDetails = () => <Workspace start="detail" />;
export const NewTask = () => <Workspace start="new" />;
export const EditTask = () => <Workspace start="edit" />;
export const NewSubtask = () => <Workspace start="subtask" />;
export const Discussion = () => <Workspace start="comment" />;
export const ManageQueues = () => <Workspace start="queues" />;
export const BranchAccess = () => <Workspace start="access" />;
export const MoveBranch = () => <Workspace start="move" />;
export const AgentGoal = () => <GoalPreview />;
