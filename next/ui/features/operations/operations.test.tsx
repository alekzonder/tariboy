import { render, screen } from "@testing-library/react";
import { expect, test } from "vitest";
import { OperationView } from "./index";
test("operation progress retains its logs until an empty response or another operation", () => {
  const operation = {
    id: BigInt(1),
    seq: BigInt(1),
    title: "Build release",
    status: "running",
    kind: "build",
    created: "",
    initiator: "operator",
    executor: "core",
  };
  const events = [
    {
      operation_id: BigInt(1),
      seq: BigInt(1),
      level: "info",
      time: "",
      message: "Files checked",
    },
  ];
  const view = render(<OperationView operation={operation} events={events} />);
  view.rerender(
    <OperationView operation={{ ...operation, seq: BigInt(2) }} loading />,
  );
  expect(screen.getByText("Files checked")).toBeTruthy();
  view.rerender(
    <OperationView operation={{ ...operation, seq: BigInt(2) }} events={[]} />,
  );
  expect(screen.queryByText("Files checked")).toBeNull();
  view.rerender(<OperationView operation={operation} events={events} />);
  view.rerender(
    <OperationView operation={{ ...operation, id: BigInt(2) }} loading />,
  );
  expect(screen.queryByText("Files checked")).toBeNull();
  view.unmount();
});
