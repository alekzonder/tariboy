import { useEffect, useRef, type ReactNode } from "react";
import { CircleCheck, CircleAlert, Info as InfoIcon, X } from "lucide-react";
import { Button, TextArea, IconButton } from "./controls.tsx";
export function Info({ rows }: { rows: Record<string, string> }) {
  return (
    <dl>
      {Object.entries(rows).map(([k, v]) => (
        <div key={k}>
          <dt>{k}</dt>
          <dd>{v}</dd>
        </div>
      ))}
    </dl>
  );
}
export function Profile({
  title,
  tag,
  description,
  rows,
}: {
  title: string;
  tag: string;
  description: string;
  rows: Record<string, string>;
}) {
  return (
    <div className="profile">
      <div className="line">
        <h1>{title}</h1>
        <code>{tag}</code>
      </div>
      <p>{description}</p>
      <Info rows={rows} />
    </div>
  );
}
export function SettingsForm({
  children,
  footer,
  submit,
}: {
  children: ReactNode;
  footer: ReactNode;
  submit: () => void;
}) {
  return (
    <form
      onSubmit={(e) => {
        e.preventDefault();
        submit();
      }}
    >
      <div className="fields">{children}</div>
      <FormFooter>{footer}</FormFooter>
    </form>
  );
}
export function Journal({ children }: { children: string }) {
  return <pre className="journal">{children}</pre>;
}
export function Failure({ children }: { children: ReactNode }) {
  return (
    <div role="alert" className="failure">
      {children}
    </div>
  );
}
export function Toast({
  children,
  type = "info",
  icon: Icon,
  action,
  dismiss,
  onPause,
}: {
  children: ReactNode;
  type?: "success" | "info" | "error";
  icon?: React.ComponentType<{ "aria-hidden": boolean }>;
  action?: ReactNode;
  dismiss?: () => void;
  onPause?: (paused: boolean) => void;
}) {
  const Mark =
    Icon ??
    (type === "success"
      ? CircleCheck
      : type === "error"
        ? CircleAlert
        : InfoIcon);
  return (
    <div
      role={type === "error" ? "alert" : "status"}
      className="toast"
      data-type={type}
      onMouseEnter={() => onPause?.(true)}
      onMouseLeave={(event) =>
        onPause?.(event.currentTarget.matches(":focus-within"))
      }
      onFocus={() => onPause?.(true)}
      onBlur={(event) =>
        onPause?.(
          event.currentTarget.matches(":hover") ||
            event.currentTarget.contains(event.relatedTarget),
        )
      }
    >
      <Mark aria-hidden />
      <span>{children}</span>
      {action}
      {dismiss && (
        <IconButton
          icon={X}
          label={
            typeof children === "string"
              ? "Dismiss " + children
              : "Dismiss notification"
          }
          onClick={dismiss}
        />
      )}
    </div>
  );
}
export function Panel({
  title,
  close,
  children,
  side = false,
}: {
  title: string;
  close: () => void;
  children: ReactNode;
  side?: boolean;
}) {
  const ref = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    const dialog = ref.current!;
    dialog.showModal();
    return () => dialog.close();
  }, []);
  return (
    <dialog
      ref={ref}
      className={side ? "sheet" : "panel"}
      aria-label={title}
      onCancel={close}
      onClick={(e) => {
        if (e.target === ref.current) close();
      }}
    >
      <div className="panel-body">
        <div className="line">
          <strong>{title}</strong>
          <IconButton icon={X} label="Close" onClick={close} />
        </div>
        {children}
      </div>
    </dialog>
  );
}

export function FormFooter({ children }: { children: ReactNode }) {
  return <div className="sheet-buttons">{children}</div>;
}
export function MailForm({
  recipient,
  send,
}: {
  recipient: string;
  send: (message: string) => void;
}) {
  return (
    <form
      onSubmit={(e) => {
        e.preventDefault();
        const text = String(
          new FormData(e.currentTarget).get("message") ?? "",
        ).trim();
        if (text) send(text);
      }}
    >
      <TextArea
        label="Mail body"
        hiddenLabel
        name="message"
        required
        autoFocus
        placeholder={"Message to " + recipient}
      />
      <Button type="submit" variant="action">
        Send mail
      </Button>
    </form>
  );
}
export function ConfirmAction({
  children,
  label,
  confirm,
  danger,
}: {
  children: ReactNode;
  label: string;
  confirm: () => void;
  danger?: boolean;
}) {
  return (
    <>
      <p>{children}</p>
      <Button variant="action" danger={danger} onClick={confirm}>
        {label}
      </Button>
    </>
  );
}
export function Sheet({
  title,
  close,
  children,
}: {
  title: string;
  close: () => void;
  children: ReactNode;
}) {
  return (
    <Panel title={title} close={close} side>
      {children}
    </Panel>
  );
}
