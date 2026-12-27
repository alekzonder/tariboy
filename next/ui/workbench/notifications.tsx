import { useEffect, useRef, useState } from "react";
import { Toast } from "@tariboy/design-system";
import { Boundary, useWorkbench } from "../runtime/provider";
import type { Registry } from "../runtime/registry";

type Notice = ReturnType<Registry["toasts"]>[number];

function TimedToast({ notice, hidden }: { notice: Notice; hidden: boolean }) {
  const { runtime, renderModule } = useWorkbench();
  const [paused, pause] = useState(false);
  const { action, key, type, icon, message, owner } = notice;
  const remaining = useRef(action ? 8000 : 4000);
  useEffect(() => {
    if (paused || hidden) return;
    const start = performance.now();
    const timer = setTimeout(() => runtime.dismiss(key), remaining.current);
    return () => {
      remaining.current -= performance.now() - start;
      clearTimeout(timer);
    };
  }, [runtime, key, hidden, paused]);
  const dismiss = () => runtime.dismiss(key);
  return (
    <Toast
      type={type}
      icon={icon}
      dismiss={dismiss}
      onPause={pause}
      action={action && renderModule(owner, action(dismiss))}
    >
      {message}
    </Toast>
  );
}

export function Notifications({ hidden }: { hidden: boolean }) {
  const { runtime } = useWorkbench();
  return (
    <div
      role="region"
      className="toast-stack"
      aria-label="Notifications"
      hidden={hidden}
    >
      {runtime.toasts().map((notice) => (
        <Boundary key={notice.key}>
          <TimedToast notice={notice} hidden={hidden} />
        </Boundary>
      ))}
    </div>
  );
}
