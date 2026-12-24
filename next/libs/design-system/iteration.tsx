import { useId, type ReactNode, type Ref } from "react";
import {
  CalendarClock,
  ChevronDown,
  Ellipsis,
  Settings2,
  Check,
} from "lucide-react";
import { Button, ListItem } from "./controls.tsx";

export function IterationBar({
  number,
  status,
  automatic,
  history,
  rules,
  settings,
  menu,
  children,
}: {
  number?: number;
  status?: string;
  automatic: string;
  history: () => void;
  rules: () => void;
  settings: () => void;
  menu?: Ref<HTMLDivElement>;
  children: ReactNode;
}) {
  return (
    <div className="workbar">
      <Button
        className="iteration"
        disabled={number === undefined}
        onClick={history}
      >
        <span className={status === "Running" ? "running-dot" : "rest-dot"} />
        {number === undefined ? "No iterations" : "Iteration #" + number}
        {number !== undefined && <ChevronDown />}
      </Button>
      <span className="run-state">{status}</span>
      <Button
        className="automation"
        aria-label={"Automatic runs: " + automatic}
        title="Automatic runs"
        onClick={rules}
      >
        <CalendarClock />
        {automatic}
      </Button>
      <Button
        className="agent-option"
        aria-label="Agent settings"
        title="Settings (F6)"
        onClick={settings}
      >
        <Settings2 />
        <span>Settings</span>
      </Button>
      <ActionsMenu menu={menu}>{children}</ActionsMenu>
    </div>
  );
}

export function IterationItem({
  number,
  trigger,
  details,
  active,
  onClick,
}: {
  number: number;
  trigger: string;
  details: string;
  active: boolean;
  onClick: () => void;
}) {
  return (
    <ListItem className="choose-run" active={active} onClick={onClick}>
      <span>
        #{number} · {trigger}
        <small>{details}</small>
      </span>
      {active && <Check />}
    </ListItem>
  );
}
export function TimelineEvent({
  children,
  status = false,
  busy,
}: {
  children: ReactNode;
  status?: boolean;
  busy?: boolean;
}) {
  return (
    <div
      className="origin"
      aria-busy={busy}
      role={status ? "status" : undefined}
    >
      {children}
    </div>
  );
}
export function ActionsMenu({
  menu,
  children,
}: {
  menu?: Ref<HTMLDivElement>;
  children: ReactNode;
}) {
  const id = useId();
  return (
    <>
      <Button
        className="agent-option"
        aria-label="Actions"
        title="Actions (F2)"
        popoverTarget={id}
      >
        <Ellipsis />
        <span>Actions</span>
      </Button>
      <div popover="auto" ref={menu} className="actions-menu" id={id}>
        {children}
      </div>
    </>
  );
}
