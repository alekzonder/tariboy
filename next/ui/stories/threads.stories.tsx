import { Example } from "./daemon/example";

export default { title: "Patterns/Threads" };
export const NewThread = () => <Example />;
export const Settings = () => <Example screen="core.threadAction" />;
export const PageNavigation = () => <Example scenario="hundred-threads" />;
export const Empty = () => <Example scenario="empty-list" />;

export const Switching = () => <Example screen="core.thread" />;
export const ModelAndEffort = () => (
  <Example screen="core.threadAction" scenario="reading-position" />
);
export const ReadingPosition = () => (
  <Example screen="core.thread" scenario="reading-position" />
);
export const SettingsEntry = () => <Example daemon={{}} />;
export const Interface = () => <Example daemon={{}} screen="core.interface" />;
export const Workspace = () => <Example daemon={{}} screen="core.workspace" />;
export const Server = () => <Example daemon={{}} screen="core.connection" />;
