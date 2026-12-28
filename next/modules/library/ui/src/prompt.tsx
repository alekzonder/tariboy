import { useState } from "react";
import { FileText } from "lucide-react";
import { Button, Field, TextInput, TextArea } from "@tariboy/design-system";
import { useQuery, useRpcClient } from "@tariboy/ui-sdk";
import { createLibraryClient } from "@tariboy/library-client";
import { promptShow, sameResource, type Entry, type Done } from "./api";

export function Prompt({
  entry,
  entries,
  done,
  back,
  remove,
  edit,
  onEdit,
  serverId,
  source,
}: {
  source?: string;
  entry?: Entry;
  entries: Entry[];
  done: Done;
  back: () => void;
  remove: () => void;
  edit: boolean;
  onEdit: () => void;
  serverId: string;
}) {
  const api = createLibraryClient(useRpcClient(serverId)).prompt;
  const [confirming, confirm] = useState(false);
  const [error, fail] = useState("");
  const [busy, wait] = useState(false);
  const query = useQuery(
    promptShow,
    {
      ref: entry?.ref ?? {
        source_id: "",
        path: "",
        kind: "prompt",
        revision: "",
      },
    },
    { serverId: entry ? serverId : "" },
  );
  if (entry && query.error) return <p role="alert">{query.error.message}</p>;
  if (entry && (!query.data || query.stale))
    return <p role="status">Loading prompt…</p>;
  if (entry && !sameResource(entry, query.data!.entry))
    return <p role="alert">Prompt changed. Reopen it from Library.</p>;
  const existing = entry?.ref.source_id === "my";
  const body = query.data?.body ?? "";
  async function run(
    target: HTMLElement,
    action: () => Promise<Entry>,
    finish: Done,
  ) {
    if (busy) return;
    wait(true);
    fail("");
    try {
      const result = await action();
      if (target.isConnected) finish(result);
    } catch (err) {
      fail((err as Error).message);
    } finally {
      wait(false);
    }
  }
  const taken = (name: string) =>
    entries.some(
      (e) =>
        e.ref.kind === "prompt" && e.ref.source_id === "my" && e.name === name,
    );
  let suggestion = entry?.name ?? "";
  if (entry && !existing) {
    let n = 1;
    while (taken(suggestion)) suggestion = entry.name + "-" + ++n;
  }
  if (!edit && entry)
    return (
      <article className="lib-detail">
        {error && <p role="alert">{error}</p>}
        <small>
          <FileText />
          Prompts · {source ?? entry.ref.source_id} ·{" "}
          {existing ? "Editable" : "Read only"}
        </small>
        <h2>{entry.name}</h2>
        <p>{entry.description}</p>
        <code>{entry.ref.path}</code>
        <div className="lib-actions">
          {confirming ? (
            <>
              <strong>Delete {entry.name} from My Library?</strong>
              <Button
                danger
                disabled={busy}
                onClick={(e) =>
                  run(
                    e.currentTarget,
                    () => api.delete({ ref: entry.ref }),
                    remove,
                  )
                }
              >
                Confirm delete
              </Button>
              <Button disabled={busy} onClick={() => confirm(false)}>
                Cancel
              </Button>
            </>
          ) : (
            <>
              <Button variant="outlined" onClick={onEdit}>
                {existing ? "Edit" : "Copy to My Library"}
              </Button>
              {existing && (
                <Button danger onClick={() => confirm(true)}>
                  Delete
                </Button>
              )}
            </>
          )}
        </div>
        <pre className="lib-body">{body}</pre>
      </article>
    );
  return (
    <form
      onSubmit={async (e) => {
        e.preventDefault();
        const form = new FormData(e.currentTarget);
        const name = String(form.get("name"));
        const description = String(form.get("description"));
        const value = String(form.get("body"));
        const text = value === body.replace(/\r\n?/g, "\n") ? body : value;
        await run(
          e.currentTarget,
          async () => {
            if (entry) {
              const { ref } = entry;
              if (existing) return api.edit({ ref, description, body: text });
              if (text === body && description === (entry.description ?? ""))
                return api.copy({ ref, name });
              const current = await api.show({ ref });
              if (!sameResource(entry, current.entry))
                throw Error("Source prompt changed. Reopen it before copying.");
            }
            return api.create({ name, description, body: text });
          },
          done,
        );
      }}
    >
      {error && <p role="alert">{error}</p>}
      <fieldset className="lib-form" disabled={busy}>
        <h2>
          {existing
            ? "Edit prompt"
            : entry
              ? "Copy to My Library"
              : "New prompt"}
        </h2>
        <Field label="Name">
          <TextInput
            name="name"
            readOnly={existing}
            required
            pattern="[a-z0-9][a-z0-9._\-]*"
            defaultValue={suggestion}
            onChange={(e) =>
              e.target.setCustomValidity(
                taken(e.target.value) ? "Name already in use" : "",
              )
            }
          />
        </Field>
        <Field label="Description (optional)">
          <TextInput name="description" defaultValue={entry?.description} />
        </Field>
        <TextArea
          name="body"
          label="Prompt"
          required
          rows={8}
          defaultValue={body}
        />
        <div className="lib-actions">
          <Button type="submit" variant="action">
            {existing ? "Save changes" : "Save prompt"}
          </Button>
          <Button type="button" onClick={back}>
            Cancel
          </Button>
        </div>
      </fieldset>
    </form>
  );
}
