import { ArrowDown, ArrowUp } from "lucide-react";
import {
  Sheet,
  Choice,
  Caption,
  IconButton,
  SidebarActions,
  Select,
} from "@tariboy/design-system";
import type { useLayout } from "./inspector";

const labels = {
  "sidebar.navigation": "Navigation",
  "sidebar.sections": "Sidebar sections",
  "context.sections": "Inspector sections",
};
export function Settings({
  layout,
  close,
}: {
  layout: ReturnType<typeof useLayout>;
  close: () => void;
}) {
  return (
    <Sheet title="Layout settings" close={close}>
      <Sections layout={layout} />
    </Sheet>
  );
}
export function Sections({
  layout: { groups },
  modern,
}: {
  layout: ReturnType<typeof useLayout>;
  modern?: boolean;
}) {
  return (
    <div className="fields">
      {groups.map(
        ({ slot, rows }) =>
          rows.length > 0 && (
            <section key={slot}>
              <Caption>{labels[slot]}</Caption>
              {rows.map((row, index) => (
                <div key={row.id}>
                  <SidebarActions>
                    <strong style={{ overflowWrap: "anywhere", flex: 1 }}>
                      {row.title}
                    </strong>
                    {rows.length > 1 && (
                      <>
                        <IconButton
                          label={"Move " + row.title + " up"}
                          icon={ArrowUp}
                          disabled={!index}
                          onClick={() => row.move(-1)}
                        />
                        <IconButton
                          label={"Move " + row.title + " down"}
                          icon={ArrowDown}
                          disabled={index === rows.length - 1}
                          onClick={() => row.move(1)}
                        />
                      </>
                    )}
                  </SidebarActions>
                  <LayoutSelect
                    modern={modern}
                    options={["Visible", "Collapsed", "Hidden"]}
                    aria-label={row.title + " visibility"}
                    value={row.mode}
                    change={(value) => row.show(value as typeof row.mode)}
                  />
                </div>
              ))}
            </section>
          ),
      )}
    </div>
  );
}

function LayoutSelect({
  modern,
  change,
  value,
  options,
  "aria-label": label,
}: {
  modern?: boolean;
  change: (v: string) => void;
  value: string | number;
  options: string[];
  "aria-label": string;
}) {
  return modern ? (
    <Choice
      label={label}
      options={options}
      value={String(value)}
      change={change}
    />
  ) : (
    <Select
      aria-label={label}
      options={options}
      value={value}
      onChange={(e) => change(e.currentTarget.value)}
    />
  );
}
