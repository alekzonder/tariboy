import { useState } from "react";
import {
  Button,
  Checkbox,
  Disclosure,
  Field,
  Combobox,
  Select,
  SettingsForm,
  TextArea,
} from "@tariboy/design-system";
import { Catalog } from "./catalog";
export default { title: "Forms/SettingsForm", component: SettingsForm };
export function Fields() {
  const [model, change] = useState("GPT-5.4");
  const [policy, set] = useState("Persistent");
  const [saved, save] = useState(false);
  return (
    <Catalog title="Settings fields">
      <SettingsForm
        submit={() => save(true)}
        footer={
          <Button variant="action" type="submit">
            Save changes
          </Button>
        }
      >
        <Disclosure title="Model" open>
          <Field label="Model">
            <Combobox
              value={model}
              onChange={(e) => change(e.target.value)}
              suggestions={["GPT-5.4", "GPT-5.3 Codex"]}
              required
            />
          </Field>
          <Field label="Session policy">
            <Select
              value={policy}
              onChange={(e) => set(e.target.value)}
              options={["Fresh", "Persistent"]}
            />
          </Field>
          <TextArea
            label="Instructions"
            rows={3}
            defaultValue="Run focused tests before reporting back."
          />
          <Checkbox label="On incoming mail" defaultChecked />
        </Disclosure>
      </SettingsForm>
      {saved && (
        <p role="status">
          Saved {model} · {policy}
        </p>
      )}
    </Catalog>
  );
}
