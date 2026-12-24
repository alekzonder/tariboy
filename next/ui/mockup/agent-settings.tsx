import { useState } from "react";
import {
  Button,
  Checkbox,
  Disclosure,
  Field,
  Combobox,
  NumberInput,
  Select,
  TextInput,
  TimeInput,
  ValidationMessage,
  Sheet,
  SettingsForm,
  TextArea,
} from "@tariboy/design-system";
import { type Config, defaultConfig, harnesses, images } from "./agent-data";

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
          : undefined;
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
        ) : suggestions ? (
          <Combobox {...props} suggestions={suggestions} />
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
  return (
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
          {field("model", "Model")}
          {field("effort", "Effort")}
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
}
