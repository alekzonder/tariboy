import { useState } from "react";
import { TopBar, IconButton } from "@tariboy/design-system";
import { Pin, PinOff } from "lucide-react";
import { Catalog } from "../catalog";
export default { title: "Components/TopBar", component: TopBar };
export function History() {
  const [first, select] = useState(false);
  const [pinned, pin] = useState(false);
  const [hidden, hide] = useState(false);
  return (
    <Catalog title="Top bar">
      <TopBar
        title={first ? "New thread" : "Thread permissions"}
        toggle={() => hide(!hidden)}
        back={first ? undefined : () => select(true)}
        forward={first ? () => select(false) : undefined}
        action={
          !first && (
            <IconButton
              icon={pinned ? PinOff : Pin}
              label={pinned ? "Unpin thread" : "Pin thread"}
              onClick={() => pin(!pinned)}
            />
          )
        }
      />
      <p role="status">{hidden ? "Sidebar hidden" : "Sidebar visible"}</p>
    </Catalog>
  );
}
