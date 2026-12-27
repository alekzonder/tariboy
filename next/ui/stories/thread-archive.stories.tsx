import { useEffect, useRef, useState } from "react";
import {
  Archive,
  ArchiveRestore,
  ArrowLeft,
  ChevronRight,
  Folder,
  Search,
  SquarePen,
  X,
} from "lucide-react";
import {
  Button,
  Composer,
  ComposerArea,
  Conversation,
  IconButton,
  SearchInput,
  SendButton,
  Session,
  WorkspaceShell,
} from "@tariboy/design-system";
import "../features/threads/archive.css";

export default { title: "Mockup/Thread archive" };

const examples = [
  [
    "Fix image validation",
    "builder",
    "Studio A",
    "8m",
    "Can we catch a missing image name before the build starts?",
    "The builder now checks the name before it reads any files. An empty name returns a field error and leaves the existing image intact.",
  ],
  [
    "Review release notes",
    "desktop",
    "Studio B",
    "22m",
    "Which changes should go in the release notes?",
    "Mention the new workspace switcher and the keyboard shortcut for search. The remaining changes are fixes to the installer.",
  ],
  [
    "Profile slow startup",
    "desktop",
    "Studio A",
    "1h",
    "What takes the most time on startup?",
    "I’m measuring startup with a clean workspace and a saved workspace.",
  ],
  [
    "Keep drafts across restarts",
    "desktop",
    "Studio B",
    "3h",
    "Does a draft survive a restart?",
    "Yes. Reopening the same thread on the same account restores the draft. A new edit takes precedence over a delayed restore.",
  ],
  [
    "Review the release checklist",
    "desktop",
    "Studio A",
    "Dec 21",
    "What’s left before the desktop release?",
    "The installer and rollback tests passed. Two items remain.\n\n- Verify the signed package on a clean machine.\n- Check the download link in the release notes.",
  ],
  [
    "Restore workspace tabs",
    "desktop",
    "Studio B",
    "Dec 18",
    "How should we reopen saved tabs?",
    "Restore the last active tab first. Load the others when the user selects them so a slow server doesn’t block startup.",
  ],
  [
    "Разбор ошибок импорта",
    "builder",
    "Studio A",
    "Dec 12",
    "Почему прервался импорт?",
    "В описании образа отсутствовало обязательное поле. Проверка теперь показывает имя поля и строку файла.",
  ],
  [
    "Publish release notes",
    "docs",
    "Studio B",
    "Nov 29",
    "Where should the release notes live?",
    "Keep the short summary on the download page and link to the full change log.",
  ],
  [
    "Check keyboard navigation",
    "desktop",
    "Studio A",
    "Nov 20",
    "Can I reach every row without a mouse?",
    "Yes. Tab reaches each thread and its action. Enter opens the focused conversation.",
  ],
  [
    "Remove duplicate retries",
    "gateway",
    "Studio A",
    "Oct 16",
    "What caused the duplicate requests?",
    "The client and the gateway both retried after a timeout. The client now reports uncertain delivery instead of resending.",
  ],
].map(([title, project, server, date, prompt, answer], id) => ({
  id,
  title,
  project,
  server,
  date,
  prompt,
  answer,
}));

type Screen = "active" | "archive" | "search" | "thread";
function Mockup({
  start = "active",
  filter = "",
  empty = false,
  busy = false,
}: {
  start?: Screen;
  filter?: string;
  empty?: boolean;
  busy?: boolean;
}) {
  const [screen, show] = useState(start);
  const [selected, select] = useState(start === "thread" ? 4 : busy ? 2 : 0);
  const [archive, setArchive] = useState(empty ? [] : [4, 5, 6, 7, 8, 9]);
  const [query, search] = useState(filter);
  const [undo, setUndo] = useState<{ id: number; reopen: boolean }>();
  const [drafts, setDrafts] = useState<Record<number, string>>({});
  const input = useRef<HTMLInputElement>(null);
  const current = examples[selected];
  const archived = archive.includes(selected);
  const browsing = screen === "archive" || screen === "search";
  const recent = examples.filter((t) => !archive.includes(t.id));
  const matches = (
    screen === "archive" ? archive.map((id) => examples[id]) : recent
  ).filter((t) => t.title.toLowerCase().includes(query.trim().toLowerCase()));
  function browse(next: "archive" | "search") {
    setUndo(undefined);
    search("");
    show(next);
  }
  function open(id: number) {
    setUndo(undefined);
    select(id);
    show(archive.includes(id) ? "thread" : "active");
  }
  function restore(id: number) {
    setArchive((old) => old.filter((i) => i !== id));
    setUndo(undefined);
    if (id === selected && screen === "thread") show("active");
  }
  function move(id: number) {
    setArchive((old) => [id, ...old]);
    if (id === selected && !browsing) {
      const next = recent.find((t) => t.id !== id);
      if (next) open(next.id);
      else show("thread");
    }
    setUndo({ id, reopen: id === selected && !browsing });
  }
  useEffect(() => {
    if (browsing) input.current?.focus();
  }, [screen, browsing]);
  useEffect(() => {
    function shortcut(e: KeyboardEvent) {
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "k") {
        e.preventDefault();
        if (browsing) input.current?.focus();
        else browse("search");
      }
    }
    window.addEventListener("keydown", shortcut);
    return () => window.removeEventListener("keydown", shortcut);
  }, [browsing]);
  useEffect(() => {
    if (!undo) return;
    const timeout = setTimeout(() => setUndo(undefined), 8000);
    return () => clearTimeout(timeout);
  }, [undo]);
  const back =
    screen === "thread"
      ? () => show("archive")
      : browsing
        ? () => open(archived ? recent[0].id : selected)
        : undefined;
  const draft = drafts[selected] ?? "";
  return (
    <div className="studio archive-demo">
      <WorkspaceShell
        title={browsing ? "Threads" : current.title}
        back={back}
        navigationKey={screen + selected}
        action={
          !browsing &&
          !archived &&
          selected !== 2 && (
            <IconButton
              className="archive-touch"
              icon={Archive}
              label="Archive thread"
              onClick={() => move(selected)}
            />
          )
        }
        sidebar={
          <>
            <div className="line">
              <strong>Default</strong>
              <small>2 servers</small>
            </div>
            <Button className="item studio-new" disabled>
              <SquarePen />
              New thread
            </Button>
            <Button
              className="item studio-search"
              active={screen === "search"}
              onClick={() => browse("search")}
            >
              <Search />
              Search<kbd>Ctrl K</kbd>
            </Button>
            <Button
              className="item studio-search"
              active={screen === "archive" || screen === "thread"}
              onClick={() => browse("archive")}
            >
              <Archive />
              Archive <small aria-hidden="true">{archive.length}</small>
            </Button>
            <nav className="studio-threads" aria-label="Recent threads">
              <h2>Recent threads</h2>
              {recent.map((t) => (
                <div className="archive-recent" key={t.id}>
                  <Button
                    className="item"
                    title={t.title}
                    active={!browsing && t.id === selected}
                    onClick={() => open(t.id)}
                  >
                    <span>{t.title}</span>
                    <time>{t.date}</time>
                    <small>
                      {t.project} · {t.server}
                    </small>
                    {t.id === 2 && (
                      <strong data-status="running">Working</strong>
                    )}
                  </Button>
                  {t.id !== 2 && (
                    <IconButton
                      icon={Archive}
                      label={"Archive " + t.title}
                      onClick={(e) => {
                        e.stopPropagation();
                        move(t.id);
                      }}
                    />
                  )}
                </div>
              ))}
            </nav>
          </>
        }
      >
        {browsing ? (
          <section className="column archive-index">
            <h1>
              {screen === "archive" ? "Archived threads" : "Search threads"}
            </h1>
            <div className="archive-search">
              <Search aria-hidden />
              <SearchInput
                ref={input}
                aria-label="Search threads"
                placeholder="Search by title"
                value={query}
                onChange={(e) => search(e.target.value)}
              />
            </div>
            <div className="archive-switch">
              <Button
                aria-pressed={screen === "search"}
                onClick={() => show("search")}
              >
                Active
              </Button>
              <Button
                aria-pressed={screen === "archive"}
                onClick={() => show("archive")}
              >
                Archived
              </Button>
              <small role="status">
                {matches.length} {matches.length === 1 ? "thread" : "threads"}
              </small>
            </div>
            {matches.length === 0 && (
              <div className="archive-empty">
                {query ? (
                  <>
                    <Search />
                    <h2>No matching threads</h2>
                    <Button
                      variant="outlined"
                      onClick={() => {
                        search("");
                        input.current?.focus();
                      }}
                    >
                      Clear search
                    </Button>
                  </>
                ) : (
                  <>
                    <Archive />
                    <h2>Archive is empty</h2>
                    <p>Archive a thread to keep it here for later.</p>
                  </>
                )}
              </div>
            )}
            {matches.map((t) => (
              <div className="archive-result" key={t.id}>
                <Button
                  title={"thread_" + (710 + t.id)}
                  onClick={() => open(t.id)}
                >
                  <span>
                    <strong>{t.title}</strong>
                    <small>
                      /projects/{t.project} · {t.server}
                    </small>
                  </span>
                  <time>{t.date}</time>
                  <ChevronRight />
                </Button>
                {screen === "archive" && (
                  <IconButton
                    icon={ArchiveRestore}
                    label={"Restore " + t.title}
                    onClick={() => restore(t.id)}
                  />
                )}
              </div>
            ))}
          </section>
        ) : (
          <Session>
            {archived && (
              <div className="archive-back">
                <Button onClick={back}>
                  <ArrowLeft />
                  Back to archive
                </Button>
              </div>
            )}
            <Conversation
              key={selected}
              entries={[
                { kind: "prompt", text: current.prompt },
                { kind: "reply", text: current.answer },
              ]}
            />
            <ComposerArea
              meta={
                <>
                  <Folder />
                  <span>
                    {current.project} · {current.server}
                  </span>
                </>
              }
            >
              {archived ? (
                <div className="archive-read">
                  <span>
                    <Archive />
                    Archived · Read only
                  </span>
                  <Button variant="outlined" onClick={() => restore(selected)}>
                    <ArchiveRestore />
                    Restore thread
                  </Button>
                </div>
              ) : (
                <Composer
                  label="Message"
                  value={draft}
                  change={(value) =>
                    setDrafts({ ...drafts, [selected]: value })
                  }
                  placeholder="Ask a follow-up"
                  submit={() => {}}
                >
                  <strong>Codex</strong>
                  <span>GPT-5.4</span>
                  <SendButton label="Send" disabled />
                </Composer>
              )}
            </ComposerArea>
          </Session>
        )}
        {undo !== undefined && (
          <div className="archive-undo" role="status">
            <Archive />
            <span>Thread archived</span>
            <Button
              onClick={() => {
                restore(undo.id);
                if (undo.reopen) {
                  select(undo.id);
                  show("active");
                }
              }}
            >
              Undo
            </Button>
            <IconButton
              icon={X}
              label="Dismiss"
              onClick={() => setUndo(undefined)}
            />
          </div>
        )}
      </WorkspaceShell>
    </div>
  );
}

export const ArchiveThread = () => <Mockup />;
export const BrowseArchive = () => <Mockup start="archive" />;
export const SearchArchive = () => <Mockup start="archive" filter="release" />;
export const ReadAndRestore = () => <Mockup start="thread" />;
export const EmptyArchive = () => <Mockup start="archive" empty />;
export const NoMatches = () => <Mockup start="archive" filter="webhook" />;
export const RunningThread = () => <Mockup busy />;
