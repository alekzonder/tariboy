import { ConfirmAction } from "@tariboy/design-system";
import { agentPanel } from "./agent-forms";
export default { title: "Forms/ConfirmAction", component: ConfirmAction };
export const StopAgent = agentPanel(["Stop agent"]);
export const ResetSession = agentPanel(["More actions", "Reset session"], 1);
export const RemoveAgent = agentPanel(["More actions", "Remove agent"], 1);
