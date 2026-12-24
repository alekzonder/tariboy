import { ActionsMenu } from "@tariboy/design-system";
import { agentPanel } from "../forms/agent-forms";
export default { title: "Components/ActionsMenu", component: ActionsMenu };
export const Running = agentPanel([]);
export const Idle = agentPanel([], 1);
export const ResetRequired = agentPanel([], 3);
