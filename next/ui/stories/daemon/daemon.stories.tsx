import type { Scenario } from "./example";
import { Example } from "./example";

function Daemon(scenario: Scenario) {
  return (
    <Example
      daemon={scenario}
      screen={
        scenario.logs
          ? "core.logs"
          : scenario.service || scenario.restart || scenario.pending
            ? "core.daemon"
            : "core.configuration"
      }
    />
  );
}

export default { title: "Mockup/Daemon settings" };
export const General = () => <Daemon />;
export const SecureAccess = () => <Daemon page="Network" secure />;
export const Certificates = () => <Daemon page="Sessions & TLS" secure />;
export const AIProxy = () => <Daemon page="AI proxy" />;
export const ReviewChanges = () => <Daemon page="Logging" review />;
export const ReloadConfig = () => <Daemon page="Logging" pending />;
export const Restart = () => <Daemon restart />;
export const Logs = () => <Daemon logs />;
export const Disconnected = () => <Daemon offline />;
export const Mail = () => <Daemon page="Mail" />;
export const OperationRetention = () => <Daemon page="Operation retention" />;

export const Search = () => <Daemon query="timeout" secure />;
export const AllSettings = () => <Daemon query="budget" all />;
export const NoMatches = () => <Daemon query="unmatched" />;
export const Management = () => <Daemon service />;
