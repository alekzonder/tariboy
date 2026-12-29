import { nativeMCP } from "./api";
import { useState } from "react";
import {
  Button,
  Checkbox,
  Field,
  Panel,
  TextArea,
  TextInput,
} from "@tariboy/design-system";
import { useMutation, useQuery } from "@tariboy/ui-sdk";
import type { CoreThreadEnvironmentResult } from "@tariboy/core-client";
import {
  imageFromThread,
  sameResource,
  libraryList,
  threadEnvironment,
  type Entry,
} from "./api";
import { Editor } from "./editor";
import { ImageAction, LocalImage } from "./publish";

type Props = {
  serverId: string;
  id: string;
  digest?: string;
  source: (e: Entry) => string;
  close: () => void;
};
export function ThreadImage(props: Props) {
  const { serverId, id, close } = props;
  const { data, error, stale } = useQuery(
    threadEnvironment,
    { id },
    { serverId },
  );
  return (
    <Panel title="Create image from thread" close={close} side>
      <div className="lib env-detail">
        {error ? (
          <p role="alert">{error.message}</p>
        ) : data && !stale ? (
          <Draft {...props} environment={data} />
        ) : (
          <p>Loading thread resources…</p>
        )}
      </div>
    </Panel>
  );
}
function Draft({
  serverId,
  id,
  source,
  environment,
  digest,
}: Props & { environment: CoreThreadEnvironmentResult }) {
  const { added, native, included } = environment;
  const parent = included?.[0]?.ref.revision ?? digest;
  const [name, set] = useState("");
  const [instructions, edit] = useState("");
  const [selected, select] = useState(added ?? []);
  const members = [
    ...(added ?? []),
    ...(native ?? []).filter((e) => !nativeMCP(e)),
  ];
  const stale = selected.some((e) => !members.some((t) => sameResource(t, e)));
  const [entry, done] = useState<Entry>();
  const draft = useMutation(imageFromThread, { serverId });
  const catalog = useQuery(
    libraryList,
    { kind: "image", source_id: "images" },
    { serverId: entry ? serverId : "" },
  );
  if (entry) {
    const built = entry.ref.kind === "image";
    const props = {
      entry,
      serverId,
      entries: catalog.data?.entries ?? [],
      done,
    };
    return (
      <div className="lib-detail">
        <h2>{entry.name}</h2>
        <p role="status">
          {built
            ? "Ready to test locally."
            : "Image source saved in My Library."}
        </p>
        {built ? (
          <>
            <code>sha256:{entry.ref.revision}</code>
            <LocalImage {...props} />
          </>
        ) : catalog.error ? (
          <p role="alert">{catalog.error.message}</p>
        ) : !catalog.data || catalog.stale ? (
          <p>Checking local tags…</p>
        ) : (
          <ImageAction {...props} />
        )}
      </div>
    );
  }
  if (draft.data)
    return (
      <Editor
        serverId={serverId}
        draft={{ ...draft.data, files: draft.data.files ?? [] }}
        done={done}
      />
    );
  return (
    <form
      className="lib-form"
      onSubmit={(e) => {
        e.preventDefault();
        if (!stale && name.trim() && !draft.isPending)
          void draft
            .mutate({
              id,
              name: name.trim(),
              instructions,
              resources: selected.map((e) => e.ref),
            })
            .catch(() => {});
      }}
    >
      <Field label="Image name">
        <TextInput
          required
          value={name}
          onChange={(e) => set(e.target.value)}
        />
      </Field>
      <TextArea
        label="Role instructions"
        rows={4}
        value={instructions}
        onChange={(e) => edit(e.target.value)}
        placeholder="Optional instructions for the new role"
      />
      {parent ? (
        <>
          <h3>Parent image</h3>
          <code>sha256:{parent}</code>
          <p>{included?.map((e) => e.name).join(", ")}</p>
        </>
      ) : null}
      <h3>Resources from this thread</h3>
      <p>
        Only portable files can be included. Review exclusions and file contents
        before saving.
      </p>
      {members.map((e) => (
        <Checkbox
          key={JSON.stringify(e.ref)}
          label={e.name + " · " + source(e)}
          checked={selected.some((t) => sameResource(t, e))}
          onChange={(event) =>
            select(
              event.target.checked
                ? [...selected, e]
                : selected.filter((t) => !sameResource(t, e)),
            )
          }
        />
      ))}
      {stale && (
        <p role="alert">
          A selected resource changed.{" "}
          <Button
            type="button"
            onClick={() =>
              select(
                selected.filter((e) => members.some((t) => sameResource(t, e))),
              )
            }
          >
            Remove unavailable selections
          </Button>
        </p>
      )}
      {draft.error && <p role="alert">{draft.error.message}</p>}
      <Button
        variant="action"
        type="submit"
        busy={draft.isPending}
        disabled={stale || !name.trim()}
      >
        Review image source
      </Button>
    </form>
  );
}
