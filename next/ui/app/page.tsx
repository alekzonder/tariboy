"use client";
import { useState } from "react";
import { threads } from "../features/threads";
import { operations } from "../features/operations";
import { Provider } from "../runtime/provider";
import { createRegistry } from "../runtime/registry";
import { Workbench } from "../workbench/shell";

export default function Page() {
  const [runtime] = useState(() => {
    const registry = createRegistry();
    registry.register(threads);
    registry.register(operations);
    return registry;
  });
  return (
    <Provider runtime={runtime}>
      <Workbench />
    </Provider>
  );
}
