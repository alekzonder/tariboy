import { useEffect, useRef, useState, type RefObject } from "react";
import { FileText, Paperclip, X } from "lucide-react";
import { Button, IconButton, ValidationMessage } from "./controls.tsx";
import { Panel } from "./panels.tsx";

export type Attachments = {
  server: string;
  unavailable?: string;
  locked?: boolean;
  files: File[];
  missing: number;
  change: (files: File[]) => void;
};

function sizeLabel(size: number) {
  if (size < 1024) return size + " B";
  return size < 1048576
    ? Math.ceil(size / 1024) + " KB"
    : +(size / 1048576).toFixed(1) + " MB";
}

function invalid(file: File, selected: File[]) {
  const { name, size } = file;
  if (
    !name ||
    name === "." ||
    name === ".." ||
    /[\\/\p{Cc}\p{Bidi_Control}\u2028\u2029]/u.test(name) ||
    new TextEncoder().encode(name).length > 255
  )
    return "Choose a file with a valid name up to 255 bytes.";
  if (selected.length >= 8) return name + " exceeds the 8 file limit.";
  if (size > 25 * 1048576) return name + " exceeds 25 MiB.";
  if (selected.reduce((sum, f) => sum + f.size, size) > 50 * 1048576)
    return name + " exceeds the 50 MiB total limit.";
}

function LocalFile({
  file,
  label,
  disabled,
  remove,
}: {
  file: File;
  label: string;
  disabled?: boolean;
  remove: () => void;
}) {
  const trigger = useRef<HTMLButtonElement>(null);
  const [preview, show] = useState(false);
  const [url, setUrl] = useState<string>();
  useEffect(() => {
    if (!/^image\/(png|jpeg|webp)$/.test(file.type)) return;
    const src = URL.createObjectURL(file);
    setUrl(src);
    return () => URL.revokeObjectURL(src);
  }, [file]);
  const dot = label.lastIndexOf(".");
  const extension = dot > 0 && label.length - dot <= 10 ? label.slice(dot) : "";
  return (
    <div className="attachment">
      <Button ref={trigger} title={label} onClick={() => show(true)}>
        {url ? (
          <img
            src={url}
            alt=""
            width={36}
            height={36}
            onError={() => setUrl(undefined)}
          />
        ) : (
          <FileText aria-hidden />
        )}
        <bdi>
          <span>{label.slice(0, label.length - extension.length)}</span>
          {extension}
        </bdi>
        <small>{sizeLabel(file.size)}</small>
      </Button>
      <IconButton
        icon={X}
        className="remove-file"
        label={"Remove " + label}
        disabled={disabled}
        onClick={remove}
      />
      {preview && (
        <Panel
          title={label}
          close={() => {
            show(false);
            requestAnimationFrame(() => trigger.current?.focus());
          }}
        >
          {url && <img src={url} alt={file.name} />}
          <span>{sizeLabel(file.size)}</span>
        </Panel>
      )}
    </div>
  );
}

export function FilePicker({
  attachments,
  form,
  disabled,
}: {
  attachments: Attachments;
  form: RefObject<HTMLFormElement | null>;
  disabled?: boolean;
}) {
  const { server, unavailable, files, missing, change } = attachments;
  const input = useRef<HTMLInputElement>(null);
  const list = useRef<HTMLDivElement>(null);
  const [error, fail] = useState("");
  const [drag, highlight] = useState(false);
  const [expanded, expand] = useState(false);
  const [capacity, setCapacity] = useState(2);
  const remaining = files.length - capacity;
  useEffect(() => {
    const node = list.current;
    if (!node || typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(([entry]) => {
      setCapacity(
        2 * Math.max(1, Math.floor((entry.contentRect.width + 6) / 246)),
      );
    });
    observer.observe(node);
    return () => observer.disconnect();
  }, []);
  function add(incoming: File[]) {
    if (disabled) return;
    if (unavailable) return fail(unavailable);
    const next = [...files];
    let message = "";
    for (const file of incoming) {
      const problem = invalid(file, next);
      if (problem) message ||= problem;
      else next.push(file);
    }
    fail(message);
    if (next.length > files.length) change(next);
  }
  useEffect(() => {
    const root =
      form.current?.closest(".conversation,.studio-start") ?? form.current;
    if (!(root instanceof HTMLElement)) return;
    function over(e: DragEvent) {
      if (!e.dataTransfer?.types.includes("Files")) return;
      e.preventDefault();
      highlight(!disabled && !unavailable);
    }
    function leave(e: DragEvent) {
      if (!(e.relatedTarget instanceof Node && root?.contains(e.relatedTarget)))
        highlight(false);
    }
    function drop(e: DragEvent) {
      highlight(false);
      if (!e.dataTransfer?.types.includes("Files")) return;
      e.preventDefault();
      const items = Array.from(e.dataTransfer.items ?? []);
      if (items.some((item) => item.webkitGetAsEntry?.()?.isDirectory))
        return fail("Choose files instead of folders.");
      add(Array.from(e.dataTransfer.files));
    }
    function paste(e: ClipboardEvent) {
      if (
        !e.clipboardData?.files.length ||
        !(e.target instanceof HTMLTextAreaElement)
      )
        return;
      e.preventDefault();
      add(Array.from(e.clipboardData.files));
    }
    root.addEventListener("dragover", over);
    root.addEventListener("dragleave", leave);
    root.addEventListener("drop", drop);
    root.addEventListener("paste", paste);
    return () => {
      root.removeEventListener("dragover", over);
      root.removeEventListener("dragleave", leave);
      root.removeEventListener("drop", drop);
      root.removeEventListener("paste", paste);
    };
  });
  const choose = () => input.current?.click();
  return (
    <>
      {!unavailable && (
        <input
          type="file"
          aria-label="Choose files"
          hidden
          multiple
          ref={input}
          disabled={disabled}
          onChange={(e) => {
            add(Array.from(e.target.files ?? []));
            e.target.value = "";
          }}
        />
      )}
      {drag && (
        <p role="status" className="file-drop">
          Drop files to attach · {server}
        </p>
      )}
      {missing > 0 && (
        <div className="attachment-warning">
          <span role="alert">
            {missing} {missing === 1 ? "file is" : "files are"} missing.
          </span>
          {!unavailable && (
            <Button variant="outlined" onClick={choose}>
              Select files again
            </Button>
          )}
          <Button onClick={() => change([])}>Remove attachments</Button>
        </div>
      )}
      <div className="attachments" ref={list}>
        {files.slice(0, expanded ? files.length : capacity).map((file, i) => {
          const duplicate = files.some(
            (f, j) => j !== i && f.name === file.name,
          );
          return (
            <LocalFile
              key={JSON.stringify([file.name, file.type, file.lastModified, i])}
              file={file}
              label={duplicate ? i + 1 + ". " + file.name : file.name}
              disabled={disabled}
              remove={() => {
                fail("");
                change(files.filter((_, j) => j !== i));
                requestAnimationFrame(() => {
                  const buttons =
                    list.current?.querySelectorAll<HTMLButtonElement>(
                      ".remove-file",
                    );
                  (
                    buttons?.[i] ??
                    buttons?.[i - 1] ??
                    form.current?.querySelector("textarea")
                  )?.focus();
                });
              }}
            />
          );
        })}
      </div>
      {remaining > 0 && (
        <Button
          className="file-count"
          aria-expanded={expanded}
          onClick={() => expand(!expanded)}
        >
          {expanded
            ? files.length + " files · Show less"
            : "Show all " + files.length + " files"}
        </Button>
      )}
      {error && <ValidationMessage>{error}</ValidationMessage>}
    </>
  );
}

export function AttachButton({
  form,
  disabled,
}: {
  form: RefObject<HTMLFormElement | null>;
  disabled?: boolean;
}) {
  return (
    <IconButton
      icon={Paperclip}
      label="Attach files"
      className="attach-files"
      disabled={disabled}
      onClick={() =>
        form.current
          ?.querySelector<HTMLInputElement>('input[type="file"]')
          ?.click()
      }
    />
  );
}

export type StoredFile = { name: string; size: number; path: string };
export function FilePath({ file }: { file: StoredFile }) {
  const [status, report] = useState("");
  return (
    <details className="file-path">
      <summary>
        <FileText aria-hidden />
        <bdi>{file.name}</bdi>
        <small>{sizeLabel(file.size)}</small>
      </summary>
      <code>{file.path}</code>
      <Button
        onClick={async () => {
          try {
            await navigator.clipboard.writeText(file.path);
            report("Copied");
          } catch {
            report("Select the path and copy it manually.");
          }
        }}
      >
        Copy path
      </Button>
      {status && <span role="status">{status}</span>}
    </details>
  );
}
