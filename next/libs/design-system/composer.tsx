import {
  useRef,
  useState,
  type ReactNode,
  type Ref,
  type ComponentProps,
} from "react";
import {
  ArrowUp,
  Square,
  Check,
  ChevronDown,
  Folder,
  FolderOpen,
  X,
} from "lucide-react";
import {
  Button,
  IconButton,
  ListItem,
  TextInput,
  ValidationMessage,
} from "./controls.tsx";

import { AttachButton, FilePicker, type Attachments } from "./attachments.tsx";

export function Composer({
  attachments,
  label,
  placeholder,
  value,
  change,
  submit,
  children,
  disabled,
  inputRef,
  completion,
}: {
  attachments?: Attachments;
  label: string;
  placeholder: string;
  value: string;
  change: (v: string) => void;
  submit: () => void;
  children: ReactNode;
  disabled?: boolean;
  completion?: Pick<
    ComponentProps<"textarea">,
    | "aria-activedescendant"
    | "aria-autocomplete"
    | "aria-controls"
    | "onSelect"
    | "onBlur"
    | "onChange"
    | "onKeyDown"
    | "onCompositionStart"
    | "onCompositionEnd"
  >;
  inputRef?: Ref<HTMLTextAreaElement>;
}) {
  const form = useRef<HTMLFormElement>(null);
  return (
    <form
      ref={form}
      onSubmit={(e) => {
        e.preventDefault();
        if (!disabled) submit();
      }}
    >
      {attachments && (
        <FilePicker
          attachments={attachments}
          form={form}
          disabled={disabled || attachments.locked}
        />
      )}
      <textarea
        {...completion}
        ref={inputRef}
        aria-label={label}
        placeholder={placeholder}
        rows={2}
        value={value}
        disabled={disabled}
        onChange={(e) => {
          change(e.target.value);
          completion?.onChange?.(e);
        }}
        onKeyDown={(e) => {
          completion?.onKeyDown?.(e);
          if (
            !e.defaultPrevented &&
            e.key === "Enter" &&
            !e.shiftKey &&
            !e.nativeEvent.isComposing
          ) {
            e.preventDefault();
            submit();
          }
        }}
      />
      <div className="controls">
        {attachments && !attachments.unavailable && (
          <AttachButton form={form} disabled={disabled || attachments.locked} />
        )}
        {children}
      </div>
    </form>
  );
}

export function ComposerArea({
  children,
  meta,
}: {
  children: ReactNode;
  meta: ReactNode;
}) {
  return (
    <div className="compose">
      {children}
      <div className="meta">{meta}</div>
    </div>
  );
}
export function TurnButton({
  cancel,
  stopping,
  disabled,
}: {
  cancel: () => void;
  stopping: boolean;
  disabled: boolean;
}) {
  return (
    <IconButton
      variant="send"
      icon={Square}
      label={stopping ? "Cancelling…" : "Cancel turn"}
      disabled={disabled || stopping}
      onClick={cancel}
    />
  );
}

export function SendButton({
  busy,
  label,
  disabled,
}: {
  label: string;
  busy?: boolean;
  disabled?: boolean;
}) {
  return (
    <IconButton
      variant="send"
      type="submit"
      icon={ArrowUp}
      busy={busy}
      disabled={disabled}
      label={label}
    />
  );
}

export function DirectoryPicker({
  cwd,
  folders,
  change,
  home,
}: {
  cwd: string;
  folders: string[];
  change: (path: string) => void;
  home?: string;
}) {
  const [path, setPath] = useState(cwd);
  const directory = useRef<HTMLDialogElement>(null);
  const display = (p: string) =>
    home && p.startsWith(home + "/") ? "~" + p.slice(home.length) : p;
  return (
    <>
      <Button
        className="folder"
        title={cwd}
        aria-label={"Working directory " + display(cwd)}
        onClick={() => {
          setPath(cwd);
          directory.current?.showModal();
        }}
      >
        <Folder />
        <span>{display(cwd)}</span>
        <ChevronDown />
      </Button>
      <dialog ref={directory} aria-label="Working directory">
        <form
          onSubmit={(e) => {
            e.preventDefault();
            if (!path.trim().startsWith("/")) return;
            change(path.trim());
            directory.current?.close();
          }}
        >
          <div className="line">
            <strong>Working directory</strong>
            <IconButton
              icon={X}
              label="Close"
              onClick={() => directory.current?.close()}
            />
          </div>
          <TextInput
            aria-label="Directory path"
            autoFocus
            value={path}
            onChange={(e) => setPath(e.target.value)}
            placeholder="/path/to/project"
          />
          {path.trim() && !path.trim().startsWith("/") && (
            <ValidationMessage>Enter an absolute path.</ValidationMessage>
          )}
          <div className="caption">Recent folders</div>
          {folders.map((f) => (
            <ListItem key={f} onClick={() => setPath(f)}>
              <FolderOpen />
              <span>{display(f)}</span>
              {path === f && <Check />}
            </ListItem>
          ))}
          <Button
            variant="action"
            type="submit"
            disabled={!path.trim().startsWith("/")}
          >
            Use folder
          </Button>
        </form>
      </dialog>
    </>
  );
}
