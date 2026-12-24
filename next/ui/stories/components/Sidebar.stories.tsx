import { Sidebar } from "../../design-system";
import Workspace from "../../mockup/workspace";
export default { title: "Components/Sidebar", component: Sidebar };
export const ThreadsAndAgents = () => <Workspace initialIndex={2} />;
export const AgentSelected = () => <Workspace initialPage="Agents" />;
