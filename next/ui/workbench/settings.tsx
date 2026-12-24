import { ArrowDown, ArrowUp } from "lucide-react";
import {
  Sheet,
  Caption,
  Field,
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
  const { panels, resize, groups } = layout;
  return (
    <Sheet title="Layout settings" close={close}>
      <div className="fields">
        <strong>Panel widths on this device</strong>
        {(["sidebar", "inspector"] as const).map((panel) => {
          const title =
            panel === "sidebar" ? "Sidebar width" : "Inspector width";
          const size =
            panels[panel === "sidebar" ? "sidebarWidth" : "inspectorWidth"];
          return (
            <Field key={panel} label={title} stacked>
              <Select
                options={["200", "220", "246", "280", "320", "360", "400"]}
                value={size}
                aria-label={title}
                onChange={(event) =>
                  resize({
                    sidebar: panels.sidebarWidth,
                    inspector: panels.inspectorWidth,
                    [panel]: Number(event.currentTarget.value),
                  })
                }
              />
            </Field>
          );
        })}
        <p>Widths are in pixels and adapt to the available space.</p>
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
                    <Select
                      options={["Visible", "Collapsed", "Hidden"]}
                      aria-label={row.title + " visibility"}
                      value={row.mode}
                      onChange={(event) =>
                        row.show(event.currentTarget.value as typeof row.mode)
                      }
                    />
                  </div>
                ))}
              </section>
            ),
        )}
      </div>
    </Sheet>
  );
}
