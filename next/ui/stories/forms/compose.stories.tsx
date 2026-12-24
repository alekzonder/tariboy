import Workspace from "../../mockup/workspace";
export default { title: "Forms/Session input" };
export const NewThread = () => <Workspace />;
export const FollowUp = () => <Workspace initialIndex={2} />;
export const SendInstructions = () => <Workspace initialPage="Agents" />;
export const RunNow = () => <Workspace initialPage="Agents" initialIndex={1} />;
export const SessionBlocked = () => (
  <Workspace initialPage="Agents" initialIndex={3} />
);
