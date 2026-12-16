import type { ReactNode } from "react";
import { NavLink, useParams } from "react-router-dom";
import { useApi } from "@/components/apiContext";
import { hostScopeTarget } from "@/lib/navRoutes";
import { ModuleScreen } from "./ModuleScreen";
import { moduleLink, useModuleCatalog } from "./useModuleCatalog";
import { ModulePageView } from "./ModulePage.view";

type Props =
  | { slot: "page" | "settings"; hostControl?: ReactNode }
  | { slot: "agent"; agent: string };

export default function ModulePage(props: Props) {
  const { owner, screen, "*": tail } = useParams();
  const { target } = useApi();
  const { screens, error, loading } = useModuleCatalog();
  const entries = screens.filter((entry) => entry.screen.slot === props.slot);
  const selected = entries.find((entry) =>
    props.slot === "agent"
      ? `${entry.module}/${entry.screen.id}` === tail
      : entry.module === owner && entry.screen.id === screen,
  );
  const detail = props.slot === "agent" || !!owner;
  const message =
    error ??
    (loading
      ? "Loading modules…"
      : detail && !selected
        ? "Module unavailable."
        : !entries.length
          ? "No module screens available."
          : null);
  const body = selected && (
    <ModuleScreen {...selected} agent={props.slot === "agent" ? props.agent : undefined} />
  );
  if (props.slot === "agent")
    return (
      body ?? (
        <p role="status" className="p-4">
          {message}
        </p>
      )
    );
  const prefix = props.slot === "page" ? "" : "/settings";
  const links = entries.map((entry) => {
    const [path, label] = moduleLink(entry);
    return (
      <NavLink
        key={path}
        to={hostScopeTarget(`${prefix}/${path}`, "", target?.id ?? "")}
        className="rounded px-3 py-1.5 text-body wrap-anywhere hover:bg-accent aria-[current=page]:bg-accent"
      >
        {label}
      </NavLink>
    );
  });
  return (
    <ModulePageView links={links} hostControl={props.hostControl} message={message}>
      {body}
    </ModulePageView>
  );
}
