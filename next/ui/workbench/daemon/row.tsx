import {
  IconButton,
  Select,
  TextInput,
  ValidationMessage,
} from "@tariboy/design-system";
import { ArrowUpRight } from "lucide-react";
import type { Setting } from "./config";
export function SettingRow({
  field,
  id,
  name,
  disabled,
  locked,
  value,
  change,
  error,
  jump,
  running,
  saved,
  next,
  showKey,
}: {
  field: Setting;
  id: string;
  name: string;
  disabled: boolean;
  locked?: boolean;
  value: string;
  change: (key: string, value: string) => void;
  error?: string;
  jump?: () => void;
  running?: string;
  saved?: string;
  next?: string;
  showKey?: boolean;
}) {
  const { key, label, hint, options, checkbox, mode } = field;
  const props = {
    id,
    value,
    disabled,
    "aria-describedby": id + "-hint" + (error ? " " + id + "-error" : ""),
    "aria-invalid": !!error,
    onChange: (e: { target: { value: string } }) => change(key, e.target.value),
  };
  return (
    <div className="daemon-row" tabIndex={-1}>
      <div>
        <label htmlFor={id}>{label}</label>
        {jump && (
          <IconButton
            icon={ArrowUpRight}
            label={"Show " + label + " in " + name}
            onClick={jump}
          />
        )}
        <p id={id + "-hint"}>
          {locked && mode ? "Requires " + mode + " access. " : null}
          {hint || key}
        </p>
        {(jump || showKey) && hint && <code>{key}</code>}
      </div>
      <div>
        {options ? (
          <Select {...props} options={options} />
        ) : checkbox ? (
          <input
            type="checkbox"
            id={id}
            aria-describedby={props["aria-describedby"]}
            disabled={disabled}
            checked={value === "true"}
            onChange={(e) => change(key, String(e.target.checked))}
          />
        ) : (
          <TextInput {...props} placeholder="Not set" />
        )}
        {error && (
          <ValidationMessage id={id + "-error"}>{error}</ValidationMessage>
        )}
        {saved !== undefined && value !== saved && (
          <p>
            Saved:{" "}
            {checkbox ? (saved === "true" ? "On" : "Off") : saved || "Not set"}
          </p>
        )}
        {running !== undefined && value !== running && (
          <p>In use: {running || "Not set"}</p>
        )}
        {next !== undefined && <p>After restart: {next || "Not set"}</p>}
      </div>
    </div>
  );
}
