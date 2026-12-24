import { useState } from "react";
import { Settings } from "../../mockup/agent-settings";
import { initialActivity } from "../../mockup/agent-data";
import { Button } from "@tariboy/design-system";
import { Catalog } from "../catalog";
export default { title: "Forms/Automatic runs", component: Settings };
function Form({ index }: { index: number }) {
  const [config, save] = useState(initialActivity[index].config);
  const [open, set] = useState(true);
  return (
    <Catalog title="Automatic runs">
      <div className="samples">
        <Button variant="outlined" onClick={() => set(true)}>
          Edit automatic runs
        </Button>
      </div>
      {open && (
        <Settings
          initial={config}
          run
          close={() => set(false)}
          save={(cfg) => {
            save(cfg);
            set(false);
          }}
        />
      )}
    </Catalog>
  );
}
export const IncomingMail = () => <Form index={0} />;
export const Interval = () => <Form index={1} />;
export const Schedule = () => <Form index={2} />;
