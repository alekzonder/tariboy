"use client";
import { useState, useEffect } from "react";
import { threads } from "../features/threads";
import { operations } from "../features/operations";
import { Provider } from "../runtime/provider";
import { createRegistry } from "../runtime/registry";
import { startModules, type ModuleStatus } from "../runtime/modules/loader";
import { createWorkspaces } from "../runtime/workspaces";
import { Workbench } from "../workbench/shell";

export default function Page() {
  const [runtime] = useState(() => {
    const registry = createRegistry();
    registry.register(threads);
    registry.register(operations);
    return { ...registry, model: createWorkspaces() };
  });
  const [status, report] = useState<ModuleStatus>();
  useEffect(() => startModules({ ...runtime, report }), [runtime]);
  return (
    <Provider runtime={runtime} workspaces={runtime.model}>
      <Workbench studio={{}} modules={status} />
    </Provider>
  );
}
