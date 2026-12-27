import { Fragment, useEffect, useState } from "react";
import { ListItem } from "@tariboy/design-system";
import { ChevronRight } from "lucide-react";
import { usePreference } from "@tariboy/ui-sdk";
import { useWorkbench } from "../runtime/provider";

const slots = [
  "sidebar.navigation",
  "sidebar.sections",
  "context.sections",
] as const;
type Mode = "Visible" | "Collapsed" | "Hidden";
type Layout = {
  sidebar?: boolean;
  inspector?: boolean;
  order?: string[];
  modes?: Record<string, Mode>;
};
export function useLayout(studio = false) {
  const { widgets, widget } = useWorkbench();
  const [stored, save] = usePreference<Layout>(
    "layout",
    {},
    { scope: "workspace" },
  );
  const layout = stored ?? {};
  const order = Array.isArray(layout.order) ? layout.order : [];
  const [sizes, resize] = usePreference(
    "widths",
    studio
      ? { sidebar: 276, inspector: 284 }
      : { sidebar: 246, inspector: 246 },
    { scope: "device" },
  );
  const width = (value: number) =>
    Number.isFinite(value) ? Math.min(400, Math.max(200, value)) : 246;
  const panels = {
    sidebar: layout.sidebar !== false,
    inspector: layout.inspector !== false,
    sidebarWidth: width(sizes?.sidebar),
    inspectorWidth: width(sizes?.inspector),
    resize(panel: "sidebar" | "inspector", value: number) {
      resize({ ...sizes, [panel]: width(value) });
    },
    toggle(panel: "sidebar" | "inspector") {
      save({ ...layout, [panel]: !panels[panel] });
    },
  };
  const groups = slots.map((slot) => {
    const rank = (id: string) =>
      order.includes(id) ? order.indexOf(id) : order.length;
    const available = widgets(slot);
    if (!studio && slot === "sidebar.navigation")
      available.push(...widgets("settings.navigation"));
    const entries = available
      .filter((w) => !studio || w.owner !== "core")
      .sort((a, b) => rank(a.id) - rank(b.id));
    const rows = entries.map(({ id, title }, index) => ({
      entry: entries[index],
      id,
      title: title || id,
      mode: layout.modes?.[id] ?? "Visible",
      show(mode: Mode) {
        save({ ...layout, modes: { ...layout.modes, [id]: mode } });
      },
      move(step: number) {
        const sequence = Array.from(
          new Set([...order, ...entries.map((w) => w.id)]),
        );
        const first = sequence.indexOf(id);
        const second = sequence.indexOf(entries[index + step].id);
        [sequence[first], sequence[second]] = [
          sequence[second],
          sequence[first],
        ];
        save({ ...layout, order: sequence });
      },
    }));
    const shown = rows.filter((row) => row.mode !== "Hidden");
    const content = shown.length
      ? shown.map((row) => (
          <Fragment key={row.id}>
            {row.mode === "Collapsed" ? (
              <ListItem
                aria-expanded={false}
                onClick={(event) => {
                  event.stopPropagation();
                  row.show("Visible");
                }}
              >
                <ChevronRight aria-hidden />
                {row.title}
              </ListItem>
            ) : (
              widget(row.entry)
            )}
          </Fragment>
        ))
      : null;
    return { slot, rows, content };
  });
  return { panels, groups };
}

export function useAgentInspector(
  active: boolean,
  layout: ReturnType<typeof useLayout>,
) {
  const [target, mount] = useState<HTMLDivElement | null>(null);
  const [expanded, show] = useState(false);
  const [mobile, setMobile] = useState(false);
  useEffect(() => {
    if (!active) return;
    const media = window.matchMedia?.("(max-width:760px)");
    if (!media) return;
    const update = () => setMobile(media.matches);
    update();
    media.addEventListener("change", update);
    return () => media.removeEventListener("change", update);
  }, [active]);
  const { panels, groups } = layout;
  const content = groups[2].content;
  if (!active || mobile) return { panels, content };
  function toggle() {
    show(!expanded);
  }
  return {
    value: { target, toggle },
    panels: {
      ...panels,
      inspector: expanded,
      toggle(panel: "sidebar" | "inspector") {
        if (panel === "inspector") toggle();
        else panels.toggle(panel);
      },
    },
    content: (
      <>
        <div ref={mount} />
        {content}
      </>
    ),
  };
}
