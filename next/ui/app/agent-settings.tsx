import { useEffect, useRef, useState, type ReactNode } from "react";
import { ChevronDown, X } from "lucide-react";
import { type Config, defaultConfig, harnesses, images } from "./agent-data";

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
          <button className="icon" aria-label="Close" onClick={close}>
            <X />
          </button>
        </div>
        {children}
      </div>
    </dialog>
  );
}

export function Settings({
  initial,
  close,
  save,
  taken = [],
  run = false,
  active = false,
}: {
  initial?: Config;
  close: () => void;
  save: (v: Config) => void;
  taken?: string[];
  run?: boolean;
  active?: boolean;
}) {
  const [cfg, set] = useState(initial || defaultConfig);
  const engines = harnesses.find((h) => h.name === cfg.harness)!;
  const duplicate = taken.includes(cfg.name);
  function field(
    key: keyof Config,
    label: string,
    choices?: string[],
    type = "text",
  ) {
    const value = String(cfg[key]);
    const change = (v: string) =>
      set({
        ...cfg,
        [key]: v,
        ...(key === "harness"
          ? { model: harnesses.find((h) => h.name === v)!.models[0] }
          : {}),
      });
    const suggestions =
      key === "model"
        ? engines.models
        : key === "effort"
          ? ["Low", "Medium", "High"]
          : null;
    return (
      <label className="field">
        {label}
        {choices ? (
          <select value={value} onChange={(e) => change(e.target.value)}>
            {choices.map((v) => (
              <option key={v}>{v}</option>
            ))}
          </select>
        ) : (
          <input
            value={value}
            type={type}
            onChange={(e) => change(e.target.value)}
            list={suggestions ? key : undefined}
            min={key === "interval" ? 1 : 0}
            required={key !== "capabilities"}
            pattern={
              key === "name"
                ? "[a-z][a-z0-9_\\-]{0,62}"
                : key === "cwd"
                  ? "/.*"
                  : undefined
            }
            title={
              key === "name"
                ? "Use lowercase letters, digits, underscores and hyphens. Start with a letter."
                : key === "cwd"
                  ? "Enter an absolute path"
                  : undefined
            }
          />
        )}
        {suggestions && (
          <datalist id={key}>
            {suggestions.map((v) => (
              <option key={v}>{v}</option>
            ))}
          </datalist>
        )}
      </label>
    );
  }
  const triggers = (
    <>
      <label className="line">
        On incoming mail
        <input
          type="checkbox"
          checked={cfg.mail}
          onChange={(e) => set({ ...cfg, mail: e.target.checked })}
        />
      </label>
      {field("timing", "Recurring runs", ["Off", "Interval", "Schedule"])}
      {cfg.timing === "Interval" &&
        field("interval", "Every (minutes)", undefined, "number")}
      {cfg.timing === "Schedule" &&
        field("at", "Daily at (UTC)", undefined, "time")}
    </>
  );
  return (
    <Panel title={initial ? "Agent settings" : "New agent"} close={close} side>
      <form
        onSubmit={(e) => {
          e.preventDefault();
          save(cfg);
        }}
      >
        <div className="fields">
          {initial && (
            <small>
              {initial.name} · Session
              {active ? " · Changes apply to the next iteration" : ""}
            </small>
          )}
          <details open={!run}>
            <summary>
              Basics
              <ChevronDown />
            </summary>
            {!initial && field("name", "Name")}
            {duplicate && <p role="alert">This name is in use.</p>}
            {field("image", "Image", images)}
            {field(
              "harness",
              "Harness",
              harnesses.map((h) => h.name),
            )}
            {field("cwd", "Working directory")}
          </details>
          <details open={!run}>
            <summary>
              Model
              <ChevronDown />
            </summary>
            {field("model", "Model")}
            {field("effort", "Effort")}
            <label className="field">
              Instructions
              <textarea
                rows={3}
                value={cfg.task}
                onChange={(e) => set({ ...cfg, task: e.target.value })}
              />
            </label>
          </details>
          <details open={run}>
            <summary>
              Run
              <ChevronDown />
            </summary>
            {triggers}
            {field("policy", "Session policy", ["Fresh", "Persistent"])}
            {field("timeout", "Timeout (seconds)", undefined, "number")}
          </details>
          <details>
            <summary>
              Access
              <ChevronDown />
            </summary>
            {field("permission", "Permission mode", [
              "Default",
              "Read only",
              "Full access",
            ])}
            {field("capabilities", "Capabilities")}
          </details>
        </div>
        <div className="sheet-buttons">
          <button type="button" className="outlined" onClick={close}>
            Cancel
          </button>
          <button
            className="action"
            disabled={duplicate || (!cfg.mail && cfg.timing === "Off")}
          >
            {initial ? "Save changes" : "Create agent"}
          </button>
        </div>
      </form>
    </Panel>
  );
}
