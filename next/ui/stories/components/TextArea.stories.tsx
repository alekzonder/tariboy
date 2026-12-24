import { TextArea } from "@tariboy/design-system";
import { fieldExample } from "../examples";
export default {
  title: "Components/TextArea",
  component: TextArea,
  decorators: [fieldExample],
  args: {
    label: "Instructions",
    rows: 3,
    placeholder: "Enter instructions",
    disabled: false,
  },
};
export const Empty = {};
export const Instructions = {
  args: { defaultValue: "Review pull requests and report issues by mail." },
};
export const MailBody = {
  args: { label: "Mail body", placeholder: "Message to developer" },
};
export const Disabled = { args: { disabled: true } };
