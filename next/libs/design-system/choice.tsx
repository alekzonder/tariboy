import {
  useId,
  useLayoutEffect,
  useRef,
  useState,
  type ReactNode,
  type KeyboardEvent,
} from "react";
import { Check, ChevronDown, ChevronsUpDown, Search } from "lucide-react";
import { Button, SearchInput, Spinner } from "./controls.tsx";

type Option = { value: string; label: string };
type Props = {
  label: string;
  value: string;
  change: (value: string) => void;
  options: (string | Option)[];
  children?: ReactNode;
  className?: string;
  disabled?: boolean;
  busy?: boolean;
  placeholder?: boolean;
  searchable?: boolean;
  custom?: boolean;
};
export function Choice({
  label,
  value,
  options,
  change,
  children,
  className = "choice-field",
  placeholder,
  busy,
  disabled,
  searchable: allowSearch,
  custom,
}: Props) {
  const trigger = useRef<HTMLButtonElement>(null);
  const popup = useRef<HTMLDivElement>(null);
  const id = useId();
  const [open, show] = useState(false);
  const [filter, search] = useState("");
  const [index, highlight] = useState(0);
  const items = options.map((o) =>
    typeof o === "string" ? { label: o, value: o } : o,
  );
  const selected = items.findIndex((o) => o.value === value);
  const text = items[selected]?.label ?? value;
  const searchable = custom || allowSearch || items.length >= 6;
  const results = items.filter((o) =>
    o.label.toLowerCase().includes(filter.trim().toLowerCase()),
  );
  const entry = filter.trim();
  if (
    custom &&
    entry &&
    !items.some((o) => o.value === entry || o.label === entry)
  )
    results.push({ label: "Use “" + entry + "”", value: entry });
  const active = results[index] ? id + "-" + index : undefined;
  const Arrow = className === "workspace-switch" ? ChevronsUpDown : ChevronDown;
  function start() {
    search("");
    highlight(Math.max(0, selected));
    show(true);
  }
  function close() {
    show(false);
    trigger.current?.focus({ preventScroll: true });
  }
  function pick(item: Option) {
    close();
    change(item.value);
  }
  useLayoutEffect(() => {
    if (!open) return;
    const menu = popup.current!;
    const anchor = trigger.current!;
    function place() {
      const box = anchor.getBoundingClientRect();
      const width = Math.min(
        innerWidth - 16,
        Math.max(box.width, searchable ? 260 : 204),
      );
      const above =
        innerHeight - box.bottom < Math.min(320, results.length * 38 + 72) &&
        box.top > innerHeight - box.bottom;
      Object.assign(menu.style, {
        width: width + "px",
        left: Math.max(8, Math.min(box.left, innerWidth - width - 8)) + "px",
        top: above ? "auto" : box.bottom + 5 + "px",
        bottom: above ? innerHeight - box.top + 5 + "px" : "auto",
        maxHeight:
          Math.max(
            80,
            Math.min(324, (above ? box.top : innerHeight - box.bottom) - 14),
          ) + "px",
      });
    }
    place();
    menu.showPopover?.();
    (menu.querySelector("input") ?? menu).focus({ preventScroll: true });
    function outside(e: Event) {
      if (
        !menu.contains(e.target as Node) &&
        !anchor.contains(e.target as Node)
      )
        show(false);
    }
    window.addEventListener("resize", place);
    document.addEventListener("pointerdown", outside, true);
    document.addEventListener("focusin", outside, true);
    document.addEventListener("scroll", outside, true);
    return () => {
      window.removeEventListener("resize", place);
      document.removeEventListener("pointerdown", outside, true);
      document.removeEventListener("focusin", outside, true);
      document.removeEventListener("scroll", outside, true);
    };
  }, [open]);
  useLayoutEffect(() => {
    if (open && active)
      document.getElementById(active)?.scrollIntoView?.({ block: "nearest" });
  }, [open, active, filter]);
  function navigate(e: KeyboardEvent) {
    if (e.nativeEvent.isComposing) return;
    if (e.key === "Tab") {
      close();
      return;
    }
    if (
      ![
        "Escape",
        "Enter",
        "ArrowUp",
        "ArrowDown",
        ...(!searchable ? [" ", "Home", "End"] : []),
      ].includes(e.key)
    )
      return;
    e.preventDefault();
    e.stopPropagation();
    if (e.key === "Escape") return close();
    const length = results.length;
    if (!length) return;
    if (e.key === "Enter" || e.key === " ") {
      if (results[index]) pick(results[index]);
      return;
    }
    highlight(
      e.key === "Home"
        ? 0
        : e.key === "End"
          ? length - 1
          : (index + length + (e.key === "ArrowUp" ? -1 : 1)) % length,
    );
  }
  return (
    <>
      <Button
        ref={trigger}
        className={"choice " + className}
        aria-label={label + ": " + (placeholder ? "Loading…" : text)}
        data-placeholder={placeholder || undefined}
        title={label}
        disabled={disabled || busy || placeholder}
        aria-busy={busy || undefined}
        aria-haspopup="listbox"
        aria-expanded={open}
        aria-controls={open ? id : undefined}
        onClick={() => (open ? close() : start())}
        onKeyDown={(e) => {
          if (e.key === "ArrowDown" || e.key === "ArrowUp") {
            e.preventDefault();
            start();
          }
        }}
      >
        {children}
        <span>{text}</span>
        {busy ? <Spinner /> : <Arrow aria-hidden />}
      </Button>
      {open && (
        <div
          ref={popup}
          popover={
            "showPopover" in HTMLElement.prototype ? "manual" : undefined
          }
          className="choice-menu"
          tabIndex={-1}
          onKeyDown={navigate}
          role={searchable ? undefined : "listbox"}
          id={searchable ? undefined : id}
          aria-label={searchable ? undefined : label}
          aria-activedescendant={searchable ? undefined : active}
        >
          {searchable && (
            <div className="choice-search">
              <Search aria-hidden />
              <SearchInput
                aria-label={"Filter " + label.toLowerCase()}
                placeholder={"Filter " + label.toLowerCase() + "…"}
                value={filter}
                aria-controls={id}
                aria-activedescendant={active}
                onChange={(e) => {
                  search(e.target.value);
                  highlight(0);
                }}
              />
            </div>
          )}
          <div
            className="choice-options"
            role={searchable ? "listbox" : undefined}
            aria-label={searchable ? label : undefined}
            id={searchable ? id : undefined}
          >
            {results.map((o, i) => (
              <div
                key={o.value}
                id={id + "-" + i}
                role="option"
                tabIndex={index === i ? 0 : -1}
                aria-selected={value === o.value}
                data-active={index === i}
                onMouseMove={() => highlight(i)}
                onMouseDown={(e) => e.preventDefault()}
                onClick={() => pick(o)}
              >
                {o.label}
                {value === o.value && <Check aria-hidden />}
              </div>
            ))}
          </div>
          {!results.length && <p role="status">No matches</p>}
        </div>
      )}
    </>
  );
}
