import { useState } from "react";
import { Button } from "@tariboy/design-system";
import { threads } from "../features/threads";
import { createScenario } from "../playground/scenarios";
import { createRegistry } from "../runtime/registry";
import { createWorkspaces } from "../runtime/workspaces";
import { Provider } from "../runtime/provider";
import { Attention } from "../workbench/attention";
import { Palette } from "../workbench/palette";
import { Settings } from "../workbench/settings";
import { useLayout } from "../workbench/inspector";

export default { title: "Workbench" };
const runtime = createRegistry();
runtime.register(threads);
runtime.register({
  id: "review",
  activate({ slots, commands }) {
    slots.register("context.sections", {
      id: "notes",
      title: "Release notes",
      component: () => <p>Review release notes</p>,
    });
    commands.register({
      id: "review",
      title: "Review changes",
      execute: () => {},
    });
  },
});
function Layout({ close }: { close: () => void }) {
  return <Settings layout={useLayout()} close={close} />;
}

function Example({
  panel,
}: {
  panel: "settings" | "palette" | "waiting" | "empty";
}) {
  const [workspaces] = useState(() =>
    createWorkspaces(createScenario("multiple-servers")),
  );
  const [open, setOpen] = useState(true);
  const close = () => setOpen(false);
  const items = ["A", "B"].map((serverId) => ({
    sourceId: "review.requests",
    id: "review",
    title: "Review release notes",
    resource: { serverId, type: "core.thread", id: "1" },
  }));
  return (
    <Provider runtime={runtime} workspaces={workspaces}>
      <Button variant="outlined" onClick={() => setOpen(true)}>
        Open panel
      </Button>
      {open &&
        (panel === "settings" ? (
          <Layout close={close} />
        ) : panel === "palette" ? (
          <Palette close={close} />
        ) : (
          <Attention close={close} items={panel === "empty" ? [] : items} />
        ))}
    </Provider>
  );
}

export const Commands = () => <Example panel="palette" />;
export const LayoutSettings = () => <Example panel="settings" />;
export const Requests = () => <Example panel="waiting" />;
export const NoRequests = () => <Example panel="empty" />;
