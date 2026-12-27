import { useState } from "react";
import "./agent-settings.css";
import { sessionChoice } from "../features/threads/session";
import {
  Button,
  Checkbox,
  Choice,
  Disclosure,
  Field,
  NumberInput,
  Select,
  TextInput,
  TimeInput,
  ValidationMessage,
  Sheet,
  SettingsForm,
  TextArea,
} from "@tariboy/design-system";
import {
  type Config,
  defaultConfig,
  efforts,
  harnesses,
  images,
} from "./agent-data";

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
    function change(value: string) {
      if (key === "harness") {
        const { models } = harnesses.find((h) => h.name === value)!;
        const model =
          !cfg.model || models.includes(cfg.model) ? cfg.model : models[0];
        set({ ...cfg, harness: value, model });
      } else {
        set({ ...cfg, [key]: value });
      }
    }
    if (choices && (key === "model" || key === "effort")) {
      const fallback =
        key === "model" ? engines.models[0] : defaultConfig.effort;
      return (
        <div className="studio-field">
          {label}
          <Choice
            key={cfg.harness + key}
            className={key === "model" ? "picker model" : "picker"}
            {...sessionChoice(
              key,
              value,
              { Default: fallback, Support: "supported", Values: choices },
              change,
            )}
          />
        </div>
      );
    }
    const props = {
      value,
      required: key !== "capabilities",
      onChange: (e: React.ChangeEvent<HTMLInputElement | HTMLSelectElement>) =>
        change(e.target.value),
    };
    return (
      <Field label={label} stacked={key === "cwd"}>
        {choices ? (
          <Select {...props} options={choices} />
        ) : type === "number" ? (
          <NumberInput {...props} min={key === "interval" ? 1 : 0} />
        ) : type === "time" ? (
          <TimeInput {...props} />
        ) : key === "name" ? (
          <TextInput
            {...props}
            aria-invalid={duplicate}
            aria-describedby={duplicate ? "name-error" : undefined}
            pattern="[a-z][a-z0-9_\-]{0,62}"
            title="Use lowercase letters, digits, underscores and hyphens. Start with a letter."
          />
        ) : key === "cwd" ? (
          <TextInput {...props} pattern="/.*" title="Enter an absolute path" />
        ) : (
          <TextInput {...props} />
        )}
      </Field>
    );
  }
  const triggers = (
    <>
      <Checkbox
        label="On incoming mail"
        checked={cfg.mail}
        onChange={(e) => set({ ...cfg, mail: e.target.checked })}
      />

      {field("timing", "Recurring runs", ["Off", "Interval", "Schedule"])}
      {cfg.timing === "Interval" &&
        field("interval", "Every (minutes)", undefined, "number")}
      {cfg.timing === "Schedule" &&
        field("at", "Daily at (UTC)", undefined, "time")}
    </>
  );
  const form = (
    <Sheet title={initial ? "Agent settings" : "New agent"} close={close}>
      <SettingsForm
        submit={() => save(cfg)}
        footer={
          <>
            <Button variant="outlined" onClick={close}>
              Cancel
            </Button>
            <Button
              type="submit"
              variant="action"
              disabled={duplicate || (!cfg.mail && cfg.timing === "Off")}
            >
              {initial ? "Save changes" : "Create agent"}
            </Button>
          </>
        }
      >
        {initial && (
          <small>
            {initial.name} · Session
            {active ? " · Changes apply to the next iteration" : ""}
          </small>
        )}
        <Disclosure title="Basics" open={!run}>
          {!initial && field("name", "Name")}
          {duplicate && (
            <ValidationMessage id="name-error">
              This name is in use.
            </ValidationMessage>
          )}
          {field("image", "Image", images)}
          {field(
            "harness",
            "Harness",
            harnesses.map((h) => h.name),
          )}
          {field("cwd", "Working directory")}
        </Disclosure>
        <Disclosure title="Model" open={!run}>
          <div className="studio-grid">
            {field("model", "Model", engines.models)}
            {field("effort", "Effort", efforts)}
          </div>
          <TextArea
            label="Instructions"
            rows={3}
            value={cfg.task}
            onChange={(e) => set({ ...cfg, task: e.target.value })}
          />
        </Disclosure>
        <Disclosure title="Run" open={run}>
          {triggers}
          {field("policy", "Session policy", ["Fresh", "Persistent"])}
          {field("timeout", "Timeout (seconds)", undefined, "number")}
        </Disclosure>
        <Disclosure title="Access">
          {field("permission", "Permission mode", [
            "Default",
            "Read only",
            "Full access",
          ])}
          {field("capabilities", "Capabilities")}
        </Disclosure>
      </SettingsForm>
    </Sheet>
  );
  return (
    <div
      className="studio agent-settings"
      data-creating={!initial || undefined}
    >
      {form}
    </div>
  );
}
