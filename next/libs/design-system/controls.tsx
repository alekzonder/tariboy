import {
  useId,
  type ComponentType,
  type ComponentProps,
  type ReactNode,
} from "react";
import {
  LoaderCircle,
  ChevronDown,
  ChevronLeft,
  ChevronRight,
} from "lucide-react";

export function Spinner() {
  return <LoaderCircle aria-hidden className="progress-icon" />;
}
export function Skeleton({
  label,
  rows = 1,
}: {
  label: string;
  rows?: number;
}) {
  return (
    <span className="skeleton" role="status" aria-label={label}>
      {Array.from({ length: rows }, (_, i) => (
        <i key={i} aria-hidden />
      ))}
    </span>
  );
}

type ButtonProps = ComponentProps<"button"> & {
  variant?: "plain" | "outlined" | "action" | "icon" | "send" | "halt";
  danger?: boolean;
  active?: boolean;
  busy?: boolean;
};

export function Button({
  variant = "plain",
  busy,
  children,
  disabled,
  danger,
  active,
  className,
  type = "button",
  ...props
}: ButtonProps) {
  return (
    <button
      type={type}
      className={[variant, danger && "danger", active && "active", className]
        .filter(Boolean)
        .join(" ")}
      {...props}
      aria-busy={busy || props["aria-busy"]}
      disabled={busy || disabled}
    >
      {busy ? (
        <>
          {!props["aria-label"] && (
            <span className="button-caption">{children}</span>
          )}
          <Spinner />
        </>
      ) : (
        children
      )}
    </button>
  );
}

export function IconButton({
  icon: Element,
  label,
  ...props
}: ButtonProps & {
  icon: ComponentType<{ "aria-hidden": boolean }>;
  label: string;
}) {
  return (
    <Button variant="icon" title={label} aria-label={label} {...props}>
      <Element aria-hidden />
    </Button>
  );
}

export function ListItem({ className = "", active, ...props }: ButtonProps) {
  return (
    <Button
      className={"item " + className}
      active={active}
      aria-current={active || undefined}
      {...props}
    />
  );
}

export function Disclosure({
  title,
  open,
  children,
}: {
  title: string;
  open?: boolean;
  children: ReactNode;
}) {
  return (
    <details open={open}>
      <summary>
        {title}
        <ChevronDown />
      </summary>
      {children}
    </details>
  );
}

export function Field({
  label,
  stacked,
  children,
}: {
  label: string;
  stacked?: boolean;
  children: ReactNode;
}) {
  return (
    <label className={stacked ? "field stacked" : "field"}>
      {label}
      {children}
    </label>
  );
}

type InputProps = Omit<ComponentProps<"input">, "type">;
export function TextInput(props: InputProps) {
  return <input type="text" {...props} />;
}
export function NumberInput(props: InputProps) {
  return <input type="number" {...props} />;
}
export function TimeInput(props: InputProps) {
  return <input type="time" {...props} />;
}
export function Combobox({
  suggestions,
  ...props
}: InputProps & { suggestions: string[] }) {
  const id = useId();
  return (
    <>
      <TextInput list={id} {...props} />
      <datalist id={id}>
        {suggestions.map((v) => (
          <option key={v} value={v} />
        ))}
      </datalist>
    </>
  );
}
export function Select({
  options,
  ...props
}: ComponentProps<"select"> & {
  options: Array<string | { value: string; label: string; disabled?: boolean }>;
}) {
  return (
    <select {...props}>
      {options.map((option) => {
        if (typeof option === "string")
          return <option key={option}>{option}</option>;
        return (
          <option
            key={option.value}
            value={option.value}
            disabled={option.disabled}
          >
            {option.label}
          </option>
        );
      })}
    </select>
  );
}
export function ValidationMessage({
  children,
  id,
}: {
  children: ReactNode;
  id?: string;
}) {
  return (
    <p id={id} role="alert">
      {children}
    </p>
  );
}
export function Checkbox({
  label,
  ...props
}: ComponentProps<"input"> & { label: string }) {
  return (
    <label className="line">
      {label}
      <input type="checkbox" {...props} />
    </label>
  );
}
export function TextArea({
  label,
  hiddenLabel,
  ...props
}: ComponentProps<"textarea"> & { label: string; hiddenLabel?: boolean }) {
  if (hiddenLabel) return <textarea aria-label={label} {...props} />;
  return (
    <label className="field">
      {label}
      <textarea {...props} />
    </label>
  );
}
export function SearchInput(props: ComponentProps<"input">) {
  return <input type="search" {...props} />;
}
export function Picker({
  label,
  value,
  options,
  change,
  children,
}: {
  label: string;
  value: string;
  options: string[];
  change: (v: string) => void;
  children?: React.ReactNode;
}) {
  return (
    <label className="picker" title={label}>
      {children}
      {value}
      <ChevronDown />
      <Select
        aria-label={label}
        value={value}
        onChange={(e) => change(e.target.value)}
        options={options}
      />
    </label>
  );
}

export function ThreadPagination({
  disabled,
  label = "Thread pages",
  more,
  page,
  count,
  change,
}: {
  page: number;
  label?: string;
  more?: boolean;
  disabled?: boolean;
  count: number;
  change: (step: -1 | 1) => void;
}) {
  if (count <= 1) return null;
  return (
    <div className="thread-pages" role="group" aria-label={label}>
      <Button disabled={disabled || page === 0} onClick={() => change(-1)}>
        <ChevronLeft aria-hidden />
        Newer
      </Button>
      <span aria-live="polite" aria-atomic="true">
        {page + 1} / {count}
        {more && "+"}
      </span>
      <Button
        disabled={disabled || page + 1 >= count}
        onClick={() => change(1)}
      >
        Older
        <ChevronRight aria-hidden />
      </Button>
    </div>
  );
}
