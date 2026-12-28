import { useCallback, useRef, useState, type ReactNode } from "react";
import {
  ContextSlot,
  type ComposerControls,
  type ComposerProps,
} from "@tariboy/ui-sdk";
import { Button } from "@tariboy/design-system";
import { useEnvironmentDraft } from "./delivery";
export type { FirstResources } from "@tariboy/ui-sdk";
export type EnvironmentControls = ReturnType<typeof useEnvironment>;
export function Environment({
  children,
  ...props
}: ComposerProps & { children: (env: EnvironmentControls) => ReactNode }) {
  return children(useEnvironment(props));
}
export function useEnvironment(props: ComposerProps) {
  const selection = useEnvironmentDraft(props.serverId, props.draftKey);
  const current = useRef(new Set<ComposerControls>());
  const [items, setItems] = useState<ComposerControls[]>([]);
  const connect = useCallback((controls: ComposerControls) => {
    const all = current.current;
    all.add(controls);
    setItems([...all]);
    return () => {
      all.delete(controls);
      setItems([...all]);
    };
  }, []);
  const menu = items.find((c) => c.completion?.["aria-controls"])?.completion;
  const each = () => [...current.current];
  const completion: ComposerControls["completion"] = {
    "aria-autocomplete": items.length ? "list" : undefined,
    "aria-controls": menu?.["aria-controls"],
    "aria-activedescendant": menu?.["aria-activedescendant"],
    onSelect: (e) => each().forEach((c) => c.completion?.onSelect?.(e)),
    onChange: (e) => each().forEach((c) => c.completion?.onChange?.(e)),
    onBlur: (e) => each().forEach((c) => c.completion?.onBlur?.(e)),
    onCompositionStart: (e) =>
      each().forEach((c) => c.completion?.onCompositionStart?.(e)),
    onCompositionEnd: (e) =>
      each().forEach((c) => c.completion?.onCompositionEnd?.(e)),
    onKeyDown: (e) => {
      for (const c of each()) {
        c.completion?.onKeyDown?.(e);
        if (e.defaultPrevented) break;
      }
    },
  };
  const orphaned = !!selection[0] && items.length === 0;
  const provider = () => each().find((c) => c.hasSelection) ?? each()[0];
  return {
    panel: (
      <>
        {orphaned && (
          <div role="alert">
            The extension for this draft selection is unavailable. Reconnect or
            discard the selection.{" "}
            <Button type="button" onClick={() => selection[1]("")}>
              Discard selection
            </Button>
          </div>
        )}
        <ContextSlot
          name="composer.suggestions"
          value={{ ...props, selection, connect }}
        />
      </>
    ),
    completion,
    blocked: !!selection[2] || orphaned || items.some((c) => c.blocked),
    hasSelection: orphaned || items.some((c) => c.hasSelection),
    restore: selection[1],
    clear: () => each().forEach((c) => c.clear()),
    firstResources: () => provider()?.firstResources(),
    change: (text: string) => {
      if (current.current.size) each().forEach((c) => c.change(text));
      else props.setDraft(text);
    },
    prepare(action: Parameters<ComposerControls["prepare"]>[0]) {
      const p = provider();
      if (p) p.prepare(action);
      else if (!selection[0] && !selection[2]) action();
    },
  };
}
