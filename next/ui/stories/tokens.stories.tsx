import { useLayoutEffect, useRef, useState } from "react";
import { Catalog } from "./catalog";

export default { title: "Foundations/Tokens" };
function Tokens({ title, groups }: { title: string; groups: string[] }) {
  const grid = useRef<HTMLDivElement>(null);
  const [tokens, setTokens] = useState<[string, string][]>([]);
  useLayoutEffect(() => {
    const style = getComputedStyle(grid.current!);
    const names = Array.from(style).filter((n) =>
      groups.some((g) => n.startsWith("--tb-" + g)),
    );
    names.sort((a, b) => a.localeCompare(b, "en", { numeric: true }));
    setTokens(names.map((name) => [name, style.getPropertyValue(name).trim()]));
  }, [groups]);
  return (
    <Catalog
      title={title}
      description="These values come from the same CSS custom properties as the workspace. Override them on a parent element to theme its children."
    >
      <div className="token-grid" ref={grid}>
        {tokens.map(([name, value]) => {
          const kind = name.slice("--tb-".length).split("-")[0];
          const token = "var(" + name + ")";
          return (
            <div key={name} className="token">
              {kind === "color" ? (
                <span className="sample" style={{ background: token }} />
              ) : kind === "radius" ? (
                <span
                  className="sample"
                  style={{
                    borderRadius: token,
                    background: "var(--tb-color-bubble)",
                  }}
                />
              ) : kind === "shadow" ? (
                <span className="sample" style={{ boxShadow: token }} />
              ) : kind === "space" ? (
                <span
                  className="sample"
                  style={{ width: token, background: "var(--tb-color-ink)" }}
                />
              ) : (
                <span
                  className="sample-size"
                  style={{
                    fontWeight: kind === "weight" ? token : undefined,
                    fontFamily: kind === "font" ? token : undefined,
                    fontSize: kind === "text" ? token : undefined,
                    lineHeight: kind === "leading" ? token : undefined,
                  }}
                >
                  {kind === "leading" ? (
                    <>
                      Workspace
                      <br />
                      overview
                    </>
                  ) : (
                    "Tariboy · 42"
                  )}
                </span>
              )}
              <code>{name}</code>
              <small>{value}</small>
            </div>
          );
        })}
      </div>
    </Catalog>
  );
}
export const Colors = () => <Tokens title="Colors" groups={["color-"]} />;
export const Typography = () => (
  <Tokens
    title="Typography"
    groups={["text-", "weight-", "font-", "leading-"]}
  />
);
export const Spacing = () => <Tokens title="Spacing" groups={["space-"]} />;
export const ShapeAndElevation = () => (
  <Tokens title="Shape and elevation" groups={["radius-", "shadow-"]} />
);
export const LayoutAndMotion = () => (
  <Tokens
    title="Layout and motion"
    groups={[
      "sidebar",
      "conversation",
      "dialog",
      "sheet",
      "transition",
      "spin",
    ]}
  />
);
