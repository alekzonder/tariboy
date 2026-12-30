import { useRef, useState } from "react";

import type { SourceAddParams } from "@tariboy/library-client";
import { useMutation } from "@tariboy/ui-sdk";
import {
  Button,
  Checkbox,
  Field,
  IconButton,
  ListItem,
  Select,
  TextInput,
} from "@tariboy/design-system";
import {
  Layers,
  Plus,
  Lock,
  Folder,
  GitBranch,
  Cloud,
  HardDrive,
  House,
  RefreshCw,
} from "lucide-react";
import { sourceAdd, sourceRefresh, sourceRemove, type Source } from "./api";

export const sourceTypes: Record<string, string> = {
  local: "Local",
  images: "Built",
  git: "Git",
  dir: "Directory",
  url: "Archive",
  registry: "Registry",
  home: "HOME",
  native: "Native MCP",
  cwd: "CWD",
};
const icons: Record<string, typeof Folder> = {
  git: GitBranch,
  registry: Cloud,
  images: HardDrive,
  home: House,
};
const managed = ["git", "dir", "url", "registry"];
const group = (kind: string) =>
  kind === "registry" ? 2 : managed.includes(kind) ? 1 : 0;
type Selection = {
  sources: Source[];
  scope: string;
  browse: (id: string) => void;
  add: () => void;
};

export function Sources({ sources, scope, browse, add }: Selection) {
  const button = <IconButton icon={Plus} label="Add source" onClick={add} />;
  return (
    <>
      <nav aria-label="Sources" className="lib-sources">
        <div className="line">
          <strong>Sources</strong>
          {button}
        </div>
        <ListItem active={!scope} onClick={() => browse("")}>
          <Layers />
          All sources
        </ListItem>
        {["On this server", "Sources", "Registries"].map((title, i) => {
          const items = sources.filter((s) => group(s.kind) === i);
          return (
            items.length > 0 && (
              <div key={title}>
                <small>{title}</small>
                {items.map((s) => {
                  const Icon = icons[s.kind] ?? Folder;
                  return (
                    <ListItem
                      key={s.id}
                      active={scope === s.id}
                      onClick={() => browse(s.id)}
                    >
                      <Icon />
                      <span>{s.name}</span>
                      {s.kind === "git" && !s.writable && <Lock />}
                    </ListItem>
                  );
                })}
              </div>
            )
          );
        })}
      </nav>
      <div className="lib-mobile">
        <Select
          aria-label="Source"
          value={scope}
          onChange={(e) => browse(e.target.value)}
          options={[
            { value: "", label: "All sources" },
            ...sources.map((s) => ({ value: s.id, label: s.name })),
          ]}
        />
        {button}
      </div>
    </>
  );
}
export function SourceTools({
  serverId,
  source,
  done,
}: {
  serverId: string;
  source: Source;
  done: (removed: boolean) => void;
}) {
  const refresh = useMutation(sourceRefresh, { serverId });
  const remove = useMutation(sourceRemove, { serverId });
  const [confirm, ask] = useState(false);
  const container = useRef<HTMLDivElement>(null);
  const error = remove.error ?? refresh.error;
  return (
    <div ref={container} className="lib-scope">
      <strong>{source.name}</strong>
      <small>
        {[
          sourceTypes[source.kind],
          source.branch,
          source.revision?.slice(0, 12),
          source.writable ? "Read & write" : "Read only",
        ]
          .filter(Boolean)
          .join(" · ")}
      </small>
      {managed.includes(source.kind) && (
        <>
          <Button
            variant="outlined"
            disabled={remove.isPending}
            busy={refresh.isPending}
            onClick={() =>
              refresh.mutate({ source_id: source.id }).then(
                () => container.current && done(false),
                () => {},
              )
            }
          >
            <RefreshCw />
            Refresh
          </Button>
          {!confirm ? (
            <Button disabled={refresh.isPending} onClick={() => ask(true)}>
              Remove source
            </Button>
          ) : (
            <>
              <p>
                Remove {source.name} and its managed checkout? Local copies,
                user directories and built images will stay.
              </p>
              <Button onClick={() => ask(false)}>Cancel</Button>
              <Button
                danger
                busy={remove.isPending}
                disabled={refresh.isPending}
                onClick={() =>
                  remove.mutate({ source_id: source.id, confirmed: true }).then(
                    () => container.current && done(true),
                    () => {},
                  )
                }
              >
                Confirm removal
              </Button>
            </>
          )}
          {error && <p role="alert">{error.message}</p>}
        </>
      )}
    </div>
  );
}
export function SourceForm({
  allowExternalDirectories,
  serverId,
  sources,
  done,
}: {
  serverId: string;
  sources: Source[];
  allowExternalDirectories?: boolean;
  done: (id: string) => void;
}) {
  const add = useMutation(sourceAdd, { serverId });
  const [kind, pick] = useState<SourceAddParams["kind"]>("git");
  const [name, set] = useState("");
  const [address, url] = useState("");
  const [branch, ref] = useState("main");
  const [write, grant] = useState(false);
  const duplicate = sources.some(
    (s) => s.name.toLowerCase() === name.trim().toLowerCase(),
  );
  const valid =
    kind === "dir"
      ? address.startsWith("/")
      : kind === "registry"
        ? /^[^\s@?#]+\/[^\s@?#]+(?:@sha256:[a-f0-9]{64})?$/.test(address) &&
          !address.includes("://")
        : /^https:\/\/[^@\s?#]+\/[^@\s?#]+$/.test(address);
  return (
    <form
      className="lib-form"
      onSubmit={(e) => {
        e.preventDefault();
        if (add.isPending || !valid || duplicate) return;
        const form = e.currentTarget;
        add
          .mutate({
            kind,
            name: name.trim(),
            address,
            ...(kind === "git" ? { branch } : {}),
            writable: write,
          })
          .then(
            (s) => {
              if (form.isConnected) done(s.id);
            },
            () => {},
          );
      }}
    >
      <h2>Add source</h2>
      <Field label="Source type">
        <Select
          value={kind}
          options={managed.map((k) => ({ value: k, label: sourceTypes[k] }))}
          onChange={(e) => {
            pick(e.target.value as typeof kind);
            grant(false);
            url("");
          }}
        />
      </Field>
      <Field label="Name">
        <TextInput
          required
          value={name}
          onChange={(e) => set(e.target.value)}
          placeholder="design-tools"
        />
      </Field>
      {duplicate && <p role="alert">This source name is in use.</p>}
      <Field
        label={
          kind === "dir"
            ? "Server directory"
            : kind === "registry"
              ? "Registry image"
              : sourceTypes[kind] + " URL"
        }
      >
        <TextInput
          required
          value={address}
          onChange={(e) => url(e.target.value)}
          placeholder={
            {
              dir: allowExternalDirectories
                ? "/srv/team"
                : "/srv/tariboy/modules/library/data/sources/team",
              git: "https://github.com/team/store.git",
              url: "https://example.org/store.zip",
              registry: "ghcr.io/team/reviewer:1.0",
            }[kind]
          }
        />
      </Field>
      {address && !valid && (
        <p role="alert">Check the address format. Leave credentials out.</p>
      )}
      {kind === "dir" && (
        <p>
          Enter an absolute path to an existing directory on the server without
          symlinks.
          {!allowExternalDirectories &&
            " It must be under TARIBOY_BASE_DIR/modules/library/data/sources/. To allow other folders, open Settings → Modules → Library on this server."}
        </p>
      )}
      {kind === "git" && (
        <Field label="Branch">
          <TextInput
            required
            value={branch}
            onChange={(e) => ref(e.target.value)}
          />
        </Field>
      )}
      {["dir", "git"].includes(kind) ? (
        <Checkbox
          label="Verify write access"
          checked={write}
          onChange={(e) => grant(e.target.checked)}
        />
      ) : (
        <p>
          {kind === "url"
            ? "Archives are read only."
            : "Register one image by tag or digest. Pull it separately."}
        </p>
      )}
      <p>Keep credentials on the server.</p>
      {add.error && <p role="alert">{add.error.message}</p>}
      <Button
        variant="action"
        disabled={duplicate || !valid || !name.trim()}
        busy={add.isPending}
        type="submit"
      >
        Add source
      </Button>
    </form>
  );
}
