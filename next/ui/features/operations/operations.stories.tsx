import { OperationView } from "./index";
import type { DaemonOperationInspectResult } from "@tariboy/core-client";

export default { title: "Operations/Timeline" };
const operation: DaemonOperationInspectResult = {
  id: BigInt(42),
  seq: BigInt(1),
  title: "Build release",
  status: "running",
  kind: "build",
  created: "",
  initiator: "operator",
  executor: "core",
  request_id: "req_build",
};
export const Running = () => (
  <div className="column thread-page">
    <OperationView
      operation={operation}
      events={[
        {
          operation_id: operation.id,
          seq: operation.seq,
          level: "info",
          time: "",
          message: "Files checked",
          current: BigInt(7),
          total: BigInt(10),
        },
      ]}
    />
  </div>
);
export const Interrupted = () => (
  <div className="column thread-page">
    <OperationView
      operation={{
        ...operation,
        status: "interrupted",
        diagnostic: {
          code: "operation.interrupted",
          hint: "Inspect for published changes before retrying.",
        },
      }}
      events={[]}
    />
  </div>
);
