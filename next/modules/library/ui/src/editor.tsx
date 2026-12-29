import { nativeMCP } from "./api";
import { useState } from "react";

import type {
  CatalogSaveParams as Draft,
  CatalogInspectResult as Detail,
} from "@tariboy/library-client";
import {
  Button,
  Checkbox,
  Field,
  Select,
  TextArea,
  TextInput,
} from "@tariboy/design-system";
import { useMutation, useRpcClient } from "@tariboy/ui-sdk";
import {
  libraryInspect,
  librarySave,
  sameResource,
  type Done,
  type Entry,
  type Source,
} from "./api";

const labels: Record<string, string> = {
  skill: "skill",
  mcp: "MCP server",
  "image-source": "agent image",
};
const manifest = "Tariboyfile.yaml";
const file = (path: string, content: string) => ({ path, content });

export function Editor({
  serverId,
  draft,
  done,
}: {
  serverId: string;
  draft: Draft;
  done: Done;
}) {
  const save = useMutation(librarySave, { serverId });
  const [name, set] = useState(draft.name);
  const [files, edit] = useState(draft.files ?? []);
  const existing = !!draft.expected_revision;
  return (
    <form
      className="lib-form"
      onSubmit={(e) => {
        e.preventDefault();
        if (save.isPending) return;
        const form = e.currentTarget;
        save
          .mutate({
            ...draft,
            name,
            files: files.filter(
              (f) =>
                !f.omitted && (draft.path !== "." || f.path === "SKILL.md"),
            ),
          })
          .then(
            (t) => {
              if (form.isConnected) done(t);
            },
            () => {},
          );
      }}
    >
      <h2>{existing ? "Edit " + labels[draft.kind] : "Review image source"}</h2>
      <Field label="Name">
        <TextInput
          required
          readOnly={existing}
          value={name}
          onChange={(e) => set(e.target.value)}
        />
      </Field>
      {!!draft.exclusions?.length && (
        <div className="lib-note">
          <strong>Excluded from the image</strong>
          <ul>
            {draft.exclusions.map((item, i) => (
              <li key={i}>{item}</li>
            ))}
          </ul>
        </div>
      )}
      <p>Review every file for secrets and private paths before saving.</p>
      {files.map((f) =>
        f.omitted || (draft.path === "." && f.path !== "SKILL.md") ? (
          <p key={f.path}>{f.path} · Kept unchanged</p>
        ) : (
          <TextArea
            key={f.path}
            label={f.path + (f.executable ? " · executable" : "")}
            rows={Math.min(14, Math.max(4, f.content.split("\n").length))}
            value={f.content}
            onChange={(e) =>
              edit(
                files.map((other) =>
                  other === f ? { ...f, content: e.target.value } : other,
                ),
              )
            }
          />
        ),
      )}
      {save.error && <p role="alert">{save.error.message}</p>}
      <Button
        variant="action"
        type="submit"
        busy={save.isPending}
        disabled={!files.length}
      >
        {existing ? "Save changes" : "Save image source"}
      </Button>
    </form>
  );
}

function imageFiles(
  body: string,
  description: string,
  from: string,
  capabilities: string,
  details: Detail[],
) {
  const files: NonNullable<Draft["files"]> = [];
  const skills = [],
    mcp = [];
  if (body) files.push(file("instructions.md", body));
  if (description) files.push(file("ROLE.md", description));
  for (const { entry, files: tree, args } of details) {
    if (!tree?.length || tree.some((f) => f.omitted))
      throw Error(
        "Cannot include " +
          entry.name +
          ". Review withheld files on the server.",
      );
    const skill = entry.ref.kind === "skill";
    const path = (skill ? "skills/" : "mcp/") + entry.name;
    const dir = "./" + path;
    if (skill) skills.push({ dir });
    else
      mcp.push({
        name: entry.name,
        dir,
        command: "./" + entry.command,
        args: args ?? [],
      });
    for (const f of tree) {
      if (!skill && f.path === manifest) continue;
      files.push({ ...f, path: path + "/" + f.path });
    }
  }
  const role = {
    schema_version: 5,
    from: from || undefined,
    capabilities: capabilities
      .trim()
      .split(/[\s,]+/)
      .filter(Boolean)
      .map((name) => ({ name })),
    prompts: body ? [{ file: "./instructions.md" }] : [],
    skills,
    mcp,
  };
  files.unshift(file(manifest, JSON.stringify(role, null, 2)));
  return files;
}
type CreateProps = {
  serverId: string;
  entries: Entry[];
  sources: Source[];
  parent?: Entry;
  kind: string;
  done: Done;
};
export function NewResource({
  serverId,
  entries,
  sources,
  kind,
  parent,
  done,
}: CreateProps) {
  const rpc = useRpcClient(serverId);
  const save = useMutation(librarySave, { serverId });
  const [name, set] = useState("");
  const [body, edit] = useState("");
  const [description, describe] = useState("");
  const [args, parameters] = useState("");
  const [command, exec] = useState("./server");
  const [dir, directory] = useState("bin");
  const [from, pin] = useState(parent ? "sha256:" + parent.ref.revision : "");
  const [capabilities, request] = useState("");
  const [selected, include] = useState<Entry[]>([]);
  const [busy, wait] = useState(false);
  const [error, fail] = useState<Error>();
  const skill = kind === "skill",
    mcp = kind === "mcp";
  const choices = entries.filter(
    (e) => !nativeMCP(e) && ["skill", "mcp"].includes(e.ref.kind),
  );
  const members = choices.filter((t) =>
    selected.some((m) => sameResource(m, t)),
  );
  const missing = members.length !== selected.length;
  const parents = entries.filter((e) => e.ref.source_id === "images");
  const duplicate = entries.some(
    (e) => e.ref.source_id === "my" && e.name === name && e.ref.kind === kind,
  );
  const conflict = members.some((e) =>
    members.some(
      (o) => o !== e && o.name === e.name && o.ref.kind === e.ref.kind,
    ),
  );
  const validPath = (s: string) =>
    /^[a-zA-Z0-9._/-]+$/.test(s) &&
    s.split("/").every((p) => !!p && p !== "." && p !== "..");
  const invalid =
    mcp &&
    (!command.startsWith("./") ||
      !validPath(command.slice(2)) ||
      !validPath(dir));
  const disabled =
    missing ||
    duplicate ||
    conflict ||
    invalid ||
    !name ||
    (skill && !description.trim()) ||
    ((skill || mcp) && !body.trim());
  return (
    <form
      className="lib-form"
      onSubmit={async (e) => {
        e.preventDefault();
        if (disabled || busy) return;
        const form = e.currentTarget;
        wait(true);
        fail(undefined);
        try {
          let files;
          if (skill) {
            files = [
              file(
                "SKILL.md",
                "---\nname: " +
                  JSON.stringify(name) +
                  "\ndescription: " +
                  JSON.stringify(description.trim()) +
                  "\n---\n\n" +
                  body,
              ),
            ];
          } else if (mcp) {
            const metadata = {
              schema_version: 5,
              mcp: [
                {
                  name,
                  dir: "./" + dir,
                  command,
                  args: args ? args.split("\n") : [],
                },
              ],
            };
            files = [
              file(manifest, JSON.stringify(metadata, null, 2)),
              { ...file(dir + "/" + command.slice(2), body), executable: true },
            ];
          } else {
            const details = await Promise.all(
              members.map((e) => libraryInspect.bind(rpc)(e.ref)),
            );
            files = imageFiles(body, description, from, capabilities, details);
          }
          if (!form.isConnected) return;
          const saved = await save.mutate({
            source_id: "my",
            kind,
            name,
            files,
          });
          if (form.isConnected) done(saved, "Saved in My Library.");
        } catch (err) {
          fail(err as Error);
        } finally {
          wait(false);
        }
      }}
    >
      <h2>New {labels[kind]}</h2>
      <p>My Library · {skill ? "SKILL.md" : mcp ? "Local stdio" : manifest}</p>
      <Field label="Name">
        <TextInput
          required
          pattern={mcp ? "[a-z][a-z0-9_\\-]{0,31}" : "[a-z0-9][a-z0-9._\\-]*"}
          value={name}
          onChange={(e) => set(e.target.value)}
          placeholder={
            skill ? "release-check" : mcp ? "playwright" : "release-agent"
          }
        />
      </Field>
      {duplicate && <p role="alert">This name is taken in My Library.</p>}
      {mcp ? (
        <>
          <Field label="Server directory">
            <TextInput
              required
              value={dir}
              onChange={(e) => directory(e.target.value)}
            />
          </Field>
          <Field label="Executable">
            <TextInput
              required
              value={command}
              onChange={(e) => exec(e.target.value)}
            />
          </Field>
          {invalid && (
            <p role="alert">
              Use a relative directory and executable, such as bin and ./server.
            </p>
          )}
          <TextArea
            label="Arguments"
            rows={3}
            value={args}
            onChange={(e) => parameters(e.target.value)}
            placeholder={"--mode\nreadonly"}
          />
          <p>
            Enter one argument per line. Keep secrets out of arguments and
            files.
          </p>
          <TextArea
            label="Executable source"
            required
            rows={7}
            value={body}
            onChange={(e) => edit(e.target.value)}
            placeholder="#!/usr/bin/env python3"
          />
          <p>
            Saving creates an executable file. Connecting requires separate
            approval.
          </p>
        </>
      ) : (
        <>
          <Field label="Description">
            <TextInput
              value={description}
              onChange={(e) => describe(e.target.value)}
              placeholder="When should this be used?"
            />
          </Field>
          <TextArea
            label="Instructions"
            required={skill}
            rows={5}
            value={body}
            onChange={(e) => edit(e.target.value)}
            placeholder={
              skill
                ? "Describe the steps the harness should follow…"
                : "What should the agent do?"
            }
          />
          {!skill && (
            <>
              <Field label="Parent image">
                <Select
                  value={from}
                  onChange={(e) => pin(e.target.value)}
                  options={[
                    { value: "", label: "No parent" },
                    ...Array.from(
                      new Map(
                        [...parents, ...(parent ? [parent] : [])].map((e) => [
                          e.ref.revision,
                          e,
                        ]),
                      ).values(),
                      (e) => ({
                        value: "sha256:" + e.ref.revision,
                        label: e.name + " · " + e.ref.revision.slice(0, 12),
                      }),
                    ),
                  ]}
                />
              </Field>
              {from && <code>{from}</code>}
              <Field label="Requested capabilities">
                <TextInput
                  value={capabilities}
                  onChange={(e) => request(e.target.value)}
                  placeholder="mail"
                />
              </Field>
              <h3>Skills and MCP</h3>
              <p>
                Selected files will be copied into this role. Check the source
                files for private data first.
              </p>
              {choices.map((t) => (
                <Checkbox
                  key={JSON.stringify(t.ref)}
                  label={
                    t.name +
                    " · " +
                    sources.find((s) => s.id === t.ref.source_id)?.name +
                    (t.command ? " · MCP" : "")
                  }
                  checked={members.includes(t)}
                  onChange={(e) =>
                    include(
                      e.target.checked
                        ? [...selected, t]
                        : selected.filter((m) => !sameResource(m, t)),
                    )
                  }
                />
              ))}
              {missing && (
                <>
                  <p role="alert">
                    A selected skill or MCP revision is unavailable. Review the
                    current selection before saving.
                  </p>
                  <Button onClick={() => include(members)}>
                    Remove unavailable selections
                  </Button>
                </>
              )}
              {conflict && <p role="alert">Choose one source per name.</p>}
            </>
          )}
        </>
      )}
      {error && <p role="alert">{error.message}</p>}
      <Button type="submit" variant="action" busy={busy} disabled={disabled}>
        Save {skill || mcp ? labels[kind] : "image source"}
      </Button>
    </form>
  );
}
