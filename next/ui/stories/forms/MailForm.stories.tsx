import { MailForm } from "@tariboy/design-system";
import { agentPanel } from "./agent-forms";
export default { title: "Forms/MailForm", component: MailForm };
export const SendMail = agentPanel(["Send mail"], 1);
export const QueueDuringRun = agentPanel(["Send mail"]);
