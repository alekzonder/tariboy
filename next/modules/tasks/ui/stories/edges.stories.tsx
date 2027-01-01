import { Workspace } from "./workspace";
export default {
  title: "Tasks/09 Edge cases",
  parameters: { layout: "fullscreen" },
};
export const LongContent = () => <Workspace start="long" />;
export const ReadError = () => <Workspace start="failed" />;
export const ConnectionLost = () => <Workspace start="offline" />;
export const UnconfirmedSave = () => <Workspace start="uncertain" />;
export const EditConflict = () => <Workspace start="conflict" />;
export const HiddenOrMissing = () => <Workspace start="missing" />;
export const MissingExtension = () => <Workspace start="unavailable" />;
export const IncompatibleApi = () => <Workspace start="incompatible" />;
export const Validation = () => <Workspace start="validation" />;
