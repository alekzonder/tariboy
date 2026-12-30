import { useEffect, useRef, useState } from "react";
import {
  ArrowLeft,
  ArrowUpRight,
  Bell,
  BookOpen,
  Check,
  FileText,
  ListChecks,
  Monitor,
  Plug,
  ScrollText,
  Search as SearchIcon,
  Server,
  Settings2,
  X,
} from "lucide-react";
import {
  Button,
  Checkbox,
  Choice,
  IconButton,
  ListItem,
  Panel,
  SearchInput,
  Select,
  TextInput,
  WorkspaceShell,
} from "@tariboy/design-system";
import {
  defaults,
  filterSections,
  matches,
  sections,
  type Values,
} from "../../workbench/daemon/config";
import "../../workbench/daemon/daemon.css";

export default {
  title: "Settings/Module settings",
  parameters: { layout: "fullscreen" },
};
const key = "sources.restrict_directory";
const modules: typeof sections = [
  {
    name: "Library",
    icon: BookOpen,
    fields: [
      {
        key,
        label: "Restrict directory sources",
        initial: "true",
        checkbox: true,
        hint: "New sources must be inside /home/studio/.tariboy-next/modules/library/data/sources",
      },
    ],
  },
  {
    name: "UI Host",
    icon: Monitor,
    fields: [
      { key: "listen", label: "Listen address", initial: "127.0.0.1:8080" },
      {
        key: "default_server.name",
        label: "Default server name",
        initial: "Local",
      },
      { key: "default_server.url", label: "Default server URL", initial: "" },
      {
        key: "default_server.mode",
        label: "Default server mode",
        initial: "local",
        options: ["local", "secure"],
      },
    ],
  },
];
const management = [
  { name: "Connection", icon: Plug },
  { name: "Daemon", icon: Settings2 },
  { name: "Operations", icon: ListChecks },
  { name: "Logs", icon: ScrollText },
];
const servers = ["Local", "Remote"];
const targets = servers.map((value) => ({
  value,
  label: "Default / " + value,
}));
const owners = [
  { name: "daemon", groups: sections, path: "config.yaml", initial: defaults },
  ...modules.map((m) => ({
    name: m.name,
    groups: [m],
    path:
      "modules/" +
      (m.name === "Library" ? "library" : "ui") +
      "/data/config.yaml",
    initial: Object.fromEntries(
      m.fields.map((f) => [f.key, f.initial]),
    ) as Values,
  })),
];
type State = { draft: Values; saved: Values; running: Values; notice?: string };
function Example({ start = "", global = false, initial = "Library" }) {
  const [query, search] = useState(start),
    [all, expand] = useState(global),
    [server, select] = useState("Local"),
    [page, show] = useState(initial);
  const [states, set] = useState<Record<string, State>>({});
  const [review, open] = useState("");
  const input = useRef<HTMLInputElement>(null),
    reader = useRef<HTMLDivElement>(null);
  const text = query.trim();
  function clear() {
    search("");
    expand(false);
  }
  function track() {
    const el = reader.current;
    if (!el || text || !sections.some((s) => s.name === page)) return;
    const entries = Array.from(
      el.querySelectorAll<HTMLElement>("[data-section]"),
    );
    const bottom =
      el.scrollTop > 0 && el.scrollTop + el.clientHeight >= el.scrollHeight - 2;
    const current = bottom
      ? entries.at(-1)
      : entries
          .filter(
            (node) =>
              node.getBoundingClientRect().top <=
              el.getBoundingClientRect().top + 42,
          )
          .at(-1);
    show(current?.dataset.section ?? "General");
  }
  function jump(name: string, id = server, field?: string) {
    clear();
    select(id);
    show(name);
    requestAnimationFrame(() => {
      reader.current?.scrollTo(0, 0);
      if (sections.some((s) => s.name === name))
        document
          .getElementById("section-" + name)
          ?.scrollIntoView({ block: "start" });
      if (field)
        document.getElementById(id + "-" + name + "-" + field)?.focus();
    });
  }
  useEffect(() => {
    if (start) input.current?.focus();
    function keydown(e: KeyboardEvent) {
      if (
        (e.ctrlKey || e.metaKey) &&
        e.key.toLowerCase() === "k" &&
        !document.querySelector("dialog[open]")
      ) {
        e.preventDefault();
        input.current?.select();
      }
    }
    window.addEventListener("keydown", keydown);
    return () => window.removeEventListener("keydown", keydown);
  }, [start]);
  const rail = (
    <nav className="settings-rail" aria-label="Settings">
      <Choice
        label="Settings for"
        value={server}
        options={targets}
        change={(id) => jump(page, id)}
      >
        <Server aria-hidden />
      </Choice>
      {[
        ["Configuration", sections],
        ["Modules", modules],
        ["Management", management],
      ].map(([title, items]) => (
        <div key={String(title)}>
          <h2>{String(title)}</h2>
          {(items as typeof management).map(({ name, icon: Icon }) => (
            <ListItem
              key={name}
              active={!text && page === name}
              onClick={() => jump(name)}
            >
              <Icon aria-hidden />
              {name}
            </ListItem>
          ))}
        </div>
      ))}
    </nav>
  );
  const blocks = (all ? servers : [server]).flatMap((id) =>
    owners
      .map((owner) => {
        const groups = text
          ? owner.name === "daemon"
            ? filterSections(text)
            : owner.groups
                .map((g) => ({
                  ...g,
                  fields: g.fields.filter((f) =>
                    matches(text, "Modules", g.name, f.key, f.label, f.hint),
                  ),
                }))
                .filter((g) => g.fields.length)
          : owner.groups.some((g) => g.name === page)
            ? owner.groups
            : [];
        return { id, owner, groups };
      })
      .filter((b) => b.groups.length),
  );
  const count = blocks.reduce(
    (n, b) => n + b.groups.reduce((m, g) => m + g.fields.length, 0),
    0,
  );
  const body = blocks.map(({ id, owner, groups }, index) => {
    const stateKey = id + "/" + owner.name;
    const tracing = id === "Local" && owner.name === "daemon";
    const original = tracing
      ? { ...owner.initial, "tracing.enabled": "true" }
      : owner.initial;
    const state = states[stateKey] ?? {
      draft: original,
      saved: original,
      running: owner.initial,
    };
    const { draft, saved, running } = state;
    function update(patch: Partial<State>) {
      set((old) => ({
        ...old,
        [stateKey]: { ...state, notice: undefined, ...patch },
      }));
    }
    function change(k: string, v: string) {
      update({ draft: { ...draft, [k]: v } });
    }
    const fields = owner.groups.flatMap((g) => g.fields);
    const dirty = fields.filter((f) => draft[f.key] !== saved[f.key]);
    const pending = fields.some((f) => saved[f.key] !== running[f.key]);
    const isModule = owner.name !== "daemon";
    const path = owner.path;
    function closeReview() {
      open("");
      requestAnimationFrame(() =>
        document.getElementById(stateKey + "-action")?.focus(),
      );
    }
    const warning =
      "Other accessible folders are allowed. Writable sources can change files there.";
    function display(k: string, value: string) {
      if (k === key)
        return value === "true"
          ? "Library folder only"
          : "Other folders allowed";
      return value || "Not set";
    }
    return (
      <article
        className="daemon-body"
        key={stateKey}
        aria-label={id + " / " + owner.name}
      >
        {(!text || (all && blocks[index - 1]?.id !== id)) && (
          <div className="daemon-bar">
            <div>
              <div className="daemon-actions">
                <h1>{id}</h1>
                <span className="daemon-running">Running</span>
              </div>
              <p>
                Default /{" "}
                {id === "Local" ? "Unix socket" : "remote.example.test"}
              </p>
            </div>
            <span className="daemon-sample">Mock data</span>
          </div>
        )}
        <div className="daemon-content">
          {groups.map(({ name, fields }) => (
            <section
              key={name}
              data-section={name}
              id={text ? undefined : "section-" + name}
            >
              <h2>{name}</h2>
              {fields
                .filter((f) => text || !f.mode || f.mode === draft.mode)
                .map((f) => {
                  const fieldId = id + "-" + name + "-" + f.key;
                  const props = {
                    id: fieldId,
                    value: draft[f.key],
                    "aria-describedby": fieldId + "-hint",
                    onChange: (e: { target: { value: string } }) =>
                      change(f.key, e.target.value),
                  };
                  return (
                    <div key={f.key} className="daemon-row">
                      <div>
                        <label htmlFor={fieldId}>{f.label}</label>
                        {text && (
                          <IconButton
                            icon={ArrowUpRight}
                            label={"Show " + f.label + " in " + name}
                            onClick={() => jump(name, id, f.key)}
                          />
                        )}
                        <p id={fieldId + "-hint"}>
                          {f.key === key && draft[key] === "false"
                            ? warning
                            : f.key === key
                              ? f.hint?.split("/").map((part, i) =>
                                  i ? (
                                    <span key={part}>
                                      <wbr />/{part}
                                    </span>
                                  ) : (
                                    part
                                  ),
                                )
                              : f.hint || f.key}
                        </p>
                        {(text || isModule) && f.hint && <code>{f.key}</code>}
                      </div>
                      <div>
                        {f.checkbox ? (
                          <input
                            type="checkbox"
                            id={fieldId}
                            aria-describedby={fieldId + "-hint"}
                            checked={draft[f.key] === "true"}
                            onChange={(e) =>
                              change(f.key, String(e.target.checked))
                            }
                          />
                        ) : f.options ? (
                          <Select {...props} options={f.options} />
                        ) : (
                          <TextInput {...props} placeholder="Not set" />
                        )}
                        {running[f.key] !== draft[f.key] &&
                          !(tracing && !dirty.length) && (
                            <p>
                              In use:{" "}
                              {f.checkbox
                                ? running[f.key] === "true"
                                  ? "On"
                                  : "Off"
                                : running[f.key] || "Not set"}
                            </p>
                          )}
                      </div>
                    </div>
                  );
                })}
            </section>
          ))}
        </div>
        {(!all || dirty.length > 0 || pending || state.notice) && (
          <div className="daemon-footer">
            <div className="daemon-actions" role="status">
              {all && <strong>{id}</strong>}
              {dirty.length ? (
                dirty.length + " unsaved change" + (dirty.length > 1 ? "s" : "")
              ) : pending ? (
                <>
                  <Check />
                  Restart to apply saved changes.
                </>
              ) : state.notice ? (
                <>
                  <Check />
                  {state.notice}
                </>
              ) : (
                <>
                  <FileText />
                  {path}
                  {isModule &&
                    " · Restart " + owner.name + " to apply changes."}
                </>
              )}
            </div>
            <div className="daemon-actions">
              {!!dirty.length && (
                <Button
                  variant="outlined"
                  onClick={() => update({ draft: saved })}
                >
                  Discard
                </Button>
              )}
              {pending && !dirty.length && isModule ? (
                <Button
                  variant="action"
                  id={stateKey + "-action"}
                  onClick={() =>
                    update({
                      running: saved,
                      notice: owner.name + " restarted on " + id + ".",
                    })
                  }
                >
                  Restart {owner.name}
                </Button>
              ) : (
                <Button
                  variant="action"
                  id={stateKey + "-action"}
                  disabled={!dirty.length}
                  onClick={() => open(stateKey)}
                >
                  Review changes
                </Button>
              )}
            </div>
          </div>
        )}
        {review === stateKey && (
          <Panel title="Review changes" close={closeReview}>
            <p>
              Save to {path} on {id}. Restart {owner.name} to apply changes.
            </p>
            <dl>
              {dirty.map((f) => (
                <div key={f.key}>
                  <dt>{f.label}</dt>
                  <dd>
                    {display(f.key, saved[f.key])} →{" "}
                    {display(f.key, draft[f.key])}
                  </dd>
                </div>
              ))}
            </dl>
            {draft[key] === "false" && <p>{warning}</p>}
            <div className="daemon-actions daemon-confirm">
              <Button variant="outlined" onClick={closeReview}>
                Cancel
              </Button>
              <Button
                variant="action"
                onClick={() => {
                  update({ saved: draft, notice: "Changes saved." });
                  closeReview();
                }}
              >
                Save changes
              </Button>
            </div>
          </Panel>
        )}
      </article>
    );
  });
  return (
    <div className="studio preferences daemon-settings">
      <WorkspaceShell
        title={all ? "Settings" : server}
        navigationKey={server + page + !!text}
        sidebar={rail}
        action={
          <>
            <Button className="return-threads" disabled>
              <ArrowLeft />
              Back to threads
            </Button>
            <IconButton icon={Bell} label="Notifications" disabled />
          </>
        }
      >
        <div className="settings-content">
          <div className="settings-finder">
            <div>
              <SearchIcon aria-hidden />
              <SearchInput
                ref={input}
                aria-label="Search settings"
                placeholder="Search settings"
                value={query}
                onChange={(e) => {
                  search(e.target.value);
                  if (!e.target.value.trim()) expand(false);
                  reader.current?.scrollTo(0, 0);
                }}
                onKeyDown={(e) => {
                  if (e.key === "Escape") clear();
                }}
              />
              {query ? (
                <IconButton
                  icon={X}
                  label="Clear search"
                  onClick={() => {
                    clear();
                    input.current?.focus();
                  }}
                />
              ) : (
                <kbd>Ctrl K</kbd>
              )}
            </div>
            {text && (
              <Checkbox
                label="All settings"
                checked={all}
                onChange={(e) => expand(e.target.checked)}
              />
            )}
          </div>
          <div className="settings-reader" ref={reader} onScroll={track}>
            {text ? (
              <div className="matches">
                <h1 aria-live="polite">
                  {count
                    ? count +
                      (count === 1 ? " result" : " results") +
                      " in " +
                      (all ? "all settings" : "Default / " + server)
                    : "No matching settings"}
                </h1>
                {!count && (
                  <p>
                    Try a shorter name or a configuration key
                    {all ? "." : ", or search all settings."}
                  </p>
                )}
                {body}
              </div>
            ) : body.length ? (
              body
            ) : (
              <div className="settings-page">
                <h1>{page}</h1>
                <p>Default / {server} · Mock data</p>
                <Button variant="outlined" onClick={() => jump("Library")}>
                  Open Library
                </Button>
              </div>
            )}
          </div>
        </div>
      </WorkspaceShell>
    </div>
  );
}
export const Library = () => <Example />;
export const Search = () => <Example start="library" />;
export const AllSettings = () => <Example start="library" global />;
export const Tracing = () => <Example start="tracing" initial="Logging" />;
export const General = () => <Example initial="General" />;
