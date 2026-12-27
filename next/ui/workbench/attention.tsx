import { useEffect, useId, useLayoutEffect, useRef, useState } from "react";
import {
  type AttentionItem,
  type AttentionSource,
  type ResourceItem,
} from "@tariboy/ui-sdk";
import {
  Bell,
  BellCheck,
  ChevronRight,
  CircleCheck,
  CircleAlert,
  Info,
  ShieldCheck,
  X,
} from "lucide-react";
import {
  Button,
  IconButton,
  ListItem,
  ValidationMessage,
} from "@tariboy/design-system";
import { useResource } from "../runtime/commands";
import { Boundary, useWorkbench } from "../runtime/provider";

type RequestRow = AttentionItem & { sourceId: string };

function requestKey({ sourceId, id, resource: r }: RequestRow) {
  return JSON.stringify([sourceId, r.serverId, r.type, r.id, id]);
}

function RequestNotice({ item, owner }: { item: RequestRow; owner: string }) {
  const { runtime, route } = useWorkbench();
  const { error, choices } = useResource(item.resource);
  const r = route.context.resource;
  const current =
    r?.type === item.resource.type &&
    r.serverId === item.resource.serverId &&
    r.id === item.resource.id;
  const dismiss = useRef<() => void>(undefined);
  // Announce a request once. Navigating away from an already seen thread must not replay it.
  useEffect(() => {
    if (current || error || choices.length) return;
    const permission = item.sourceId === "core.permissions";
    dismiss.current = runtime.publish(owner, {
      type: "info",
      icon: permission ? ShieldCheck : Bell,
      message: permission ? "Permission required" : "Needs attention",
      display: "toast",
      action: (close) => <ResourceButton item={item} close={close} review />,
    });
    return dismiss.current;
  }, []);
  useEffect(() => {
    if (current) dismiss.current?.();
  }, [current]);
  return null;
}

function Source({
  source: useItems,
  publish,
}: {
  source: AttentionSource["source"];
  publish: (items: readonly AttentionItem[]) => void;
}) {
  const items = useItems();
  // Hooks can rebuild the same list on every render.
  const snapshot = JSON.stringify(items);
  if (!Array.isArray(items)) throw new Error("Invalid attention source");
  useLayoutEffect(() => publish(items), [snapshot]);
  useLayoutEffect(() => () => publish([]), []);
  return null;
}

export function useAttention() {
  const { runtime, profileKey, renderModule } = useWorkbench();
  const [values, set] = useState<Record<string, readonly AttentionItem[]>>({});
  const items: RequestRow[] = [];
  const sources = runtime
    .attention()
    .map(({ key, id: sourceId, owner, source }) => {
      const id = key + profileKey;
      const rows = (values[id] ?? []).map((item) => ({ ...item, sourceId }));
      items.push(...rows);
      return (
        <Boundary key={id}>
          {rows.map((item) => (
            <RequestNotice item={item} owner={owner} key={requestKey(item)} />
          ))}
          {renderModule(
            owner,
            <Source
              source={source}
              publish={(rows) =>
                set((prev) => {
                  const next = { ...prev };
                  if (rows.length) next[id] = rows;
                  else delete next[id];
                  return next;
                })
              }
            />,
          )}
        </Boundary>
      );
    });
  return { sources, items };
}

export function ResourceButton({
  item,
  close,
  request,
  review,
}: {
  item: ResourceItem;
  request?: boolean;
  review?: boolean;
  close: () => void;
}) {
  const { label, error, choices, open } = useResource(item.resource);
  const [selected, select] = useState(false);
  const [invalid, setInvalid] = useState(false);
  function visit(id?: string) {
    try {
      open(id);
      close();
    } catch {
      setInvalid(true);
    }
  }
  const name = item.title + " · " + label;
  const choose = () => (error || choices.length ? select(true) : visit());
  return (
    <>
      {review ? (
        <Button onClick={choose}>Review</Button>
      ) : request ? (
        <Button className="notice-row" onClick={choose}>
          <ShieldCheck aria-hidden />
          <span>
            <strong>{item.title}</strong>{" "}
            <span className="notice-separator">·</span> <small>{label}</small>
          </span>
          <ChevronRight aria-hidden />
        </Button>
      ) : (
        <ListItem onClick={choose}>{name}</ListItem>
      )}
      {invalid ? (
        <ValidationMessage>Invalid resource link.</ValidationMessage>
      ) : (
        selected &&
        (error ? (
          <ValidationMessage>{error}</ValidationMessage>
        ) : (
          <div>
            Choose a workspace
            {choices.map((group) => (
              <ListItem key={group.id} onClick={() => visit(group.id)}>
                {group.name}
              </ListItem>
            ))}
          </div>
        ))
      )}
    </>
  );
}

export function Attention({
  items,
  close,
}: {
  items: RequestRow[];
  close: () => void;
}) {
  const { runtime } = useWorkbench();
  const recent = runtime.recent();
  const [tab, select] = useState(0);
  const panel = useRef<HTMLDivElement>(null);
  const id = useId();
  useLayoutEffect(() => {
    const node = panel.current!;
    node.showPopover?.();
    node.querySelector<HTMLElement>('[aria-selected="true"]')?.focus();
  }, []);
  useEffect(() => {
    function outside(e: Event) {
      const target = e.target;
      if (
        target instanceof Element &&
        !panel.current?.contains(target) &&
        !target.closest(".notice-bell")
      )
        close();
    }
    function key(e: KeyboardEvent) {
      if (e.key === "Escape") close();
    }
    document.addEventListener("pointerdown", outside);
    document.addEventListener("focusin", outside);
    document.addEventListener("keydown", key);
    return () => {
      document.removeEventListener("pointerdown", outside);
      document.removeEventListener("focusin", outside);
      document.removeEventListener("keydown", key);
    };
  }, [close]);
  return (
    <div
      ref={panel}
      className="notice-center"
      popover={"showPopover" in HTMLElement.prototype ? "manual" : undefined}
      role="dialog"
      aria-label="Notifications"
    >
      <div className="line">
        <h2>Notifications</h2>
        <IconButton label="Close notifications" icon={X} onClick={close} />
      </div>
      <div role="tablist" aria-label="Notifications">
        {["Needs attention", "Recent"].map((name, i) => (
          <Button
            key={name}
            id={id + i}
            role="tab"
            aria-selected={tab === i}
            tabIndex={i === tab ? 0 : -1}
            aria-controls={id}
            onClick={() => select(i)}
            onKeyDown={(e) => {
              if (!["ArrowLeft", "ArrowRight", "Home", "End"].includes(e.key))
                return;
              e.preventDefault();
              const next = e.key === "Home" ? 0 : e.key === "End" ? 1 : 1 - i;
              select(next);
              document.getElementById(id + next)?.focus();
            }}
          >
            {name}
            {i === 0 && items.length > 0 && <span>{items.length}</span>}
          </Button>
        ))}
      </div>
      <div id={id} role="tabpanel" aria-labelledby={id + tab} tabIndex={0}>
        {tab === 0 &&
          items.map((item) => (
            <ResourceButton
              key={requestKey(item)}
              item={item}
              request
              close={close}
            />
          ))}
        {tab === 1 &&
          recent.map(({ key, icon, type, message, detail, time }) => {
            const Icon =
              icon ??
              (type === "success"
                ? CircleCheck
                : type === "error"
                  ? CircleAlert
                  : Info);
            const minutes = Math.floor((Date.now() - time) / 60000);
            return (
              <div key={key} className="notice-row">
                <Boundary>
                  <Icon aria-hidden />
                </Boundary>
                <span>
                  <strong>{message}</strong>
                  {detail && <small>{detail}</small>}
                </span>
                <time dateTime={new Date(time).toISOString()}>
                  {minutes < 1
                    ? "Now"
                    : minutes < 60
                      ? minutes + "m"
                      : Math.floor(minutes / 60) + "h"}
                </time>
              </div>
            );
          })}
        {!(tab ? recent : items).length && (
          <p className="notice-empty">
            <BellCheck aria-hidden />
            {tab ? "No recent notifications." : "Nothing needs your attention."}
          </p>
        )}
      </div>
    </div>
  );
}
