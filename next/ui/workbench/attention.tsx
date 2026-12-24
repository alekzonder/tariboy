import { useLayoutEffect, useState } from "react";
import {
  ModuleProvider,
  type AttentionItem,
  type AttentionSource,
  type ResourceItem,
} from "@tariboy/ui-sdk";
import { ListItem, Panel, ValidationMessage } from "@tariboy/design-system";
import { useResource } from "../runtime/commands";
import { Boundary, useWorkbench } from "../runtime/provider";

type RequestRow = AttentionItem & { sourceId: string };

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
  const { runtime, profileKey } = useWorkbench();
  const [values, set] = useState<Record<string, readonly AttentionItem[]>>({});
  const items: RequestRow[] = [];
  const sources = runtime
    .attention()
    .map(({ key, id: sourceId, owner, source }) => {
      const id = key + profileKey;
      for (const item of values[id] ?? []) items.push({ ...item, sourceId });
      return (
        <Boundary key={id}>
          <ModuleProvider value={owner}>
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
            />
          </ModuleProvider>
        </Boundary>
      );
    });
  return { sources, items };
}

export function ResourceButton({
  item,
  close,
}: {
  item: ResourceItem;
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
  return (
    <>
      <ListItem
        onClick={() => (error || choices.length ? select(true) : visit())}
      >
        {item.title} · {label}
      </ListItem>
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
  return (
    <Panel title="Attention center" close={close}>
      {items.length ? (
        items.map((item) => (
          <ResourceButton
            key={JSON.stringify([
              item.sourceId,
              item.resource.serverId,
              item.resource.type,
              item.resource.id,
              item.id,
            ])}
            item={item}
            close={close}
          />
        ))
      ) : (
        <p>Nothing needs your attention.</p>
      )}
    </Panel>
  );
}
