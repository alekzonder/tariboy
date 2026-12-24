import Workspace from "../mockup/workspace";

export default { title: "Mockup/Workspace" };
export const NewThread = () => <Workspace />;
export const Thread = () => <Workspace initialIndex={2} />;
export const WorkingAgent = () => <Workspace initialPage="Agents" />;
export const CompletedIteration = () => (
  <Workspace initialPage="Agents" initialIndex={1} />
);
export const FailedIteration = () => (
  <Workspace initialPage="Agents" initialIndex={2} />
);
export const ResetRequired = () => (
  <Workspace initialPage="Agents" initialIndex={3} />
);
export const AgentImage = () => <Workspace initialPage="Agent images" />;
