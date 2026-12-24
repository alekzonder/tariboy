import { useEffect, useState } from "react";
import { Catalog } from "./catalog";

export default { title: "Overview" };
type RecordEntry = { title: string; id: string; type: string; name: string };
const controls = new Set([
  "Field",
  "FormFooter",
  "Checkbox",
  "Combobox",
  "DirectoryPicker",
  "TextArea",
  "TextInput",
  "NumberInput",
  "TimeInput",
  "SearchInput",
  "Select",
  "Picker",
  "ValidationMessage",
]);
export function Library() {
  const [items, set] = useState<RecordEntry[]>([]);
  const [failed, fail] = useState(false);
  useEffect(() => {
    fetch("./index.json")
      .then((response) => response.json())
      .then((index) =>
        set(
          Object.values<RecordEntry>(index.entries).filter(
            (s) => s.type === "story",
          ),
        ),
      )
      .catch(() => fail(true));
  }, []);
  const groups = [
    "Form controls",
    "Forms",
    "Components",
    "Patterns",
    "Foundations",
    "Mockup",
  ];
  return (
    <Catalog
      title="Tariboy design system"
      description="Browse individual controls, complete forms and the interactive workspace. Each example uses the same components as the mockup."
    >
      {failed ? (
        <p role="alert">Could not load the Storybook index.</p>
      ) : !items.length ? (
        <p role="status">Loading examples…</p>
      ) : (
        groups.map((group) => {
          const links = new Map<string, RecordEntry[]>();
          for (const story of items) {
            const [category, component] = story.title.split("/");
            if (
              (controls.has(component) ? "Form controls" : category) !== group
            )
              continue;
            const name = group === "Foundations" ? story.name : component;
            const entries = links.get(name) || [];
            entries.push(story);
            links.set(name, entries);
          }
          return (
            <section key={group} className="directory">
              <h2>{group}</h2>
              <div>
                {[...links]
                  .sort(([a], [b]) => a.localeCompare(b))
                  .map(([label, entries]) => (
                    <a
                      key={label}
                      href={"./?path=/story/" + entries[0].id}
                      target="_top"
                    >
                      {label}
                      <small>{entries.length}</small>
                    </a>
                  ))}
              </div>
            </section>
          );
        })
      )}
    </Catalog>
  );
}
