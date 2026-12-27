import { useEffect, useRef, useState } from "react";
import {
  Archive,
  ArchiveRestore,
  Bell,
  BellCheck,
  Check,
  ChevronRight,
  CircleCheck,
  Folder,
  RotateCcw,
  ShieldCheck,
  X,
} from "lucide-react";
import {
  Button,
  Composer,
  ComposerArea,
  Conversation,
  FormFooter,
  IconButton,
  Panel,
  SendButton,
  Session,
  WorkspaceShell,
} from "@tariboy/design-system";
import "./notifications.css";

export default { title: "Mockup/Notifications" };

const requests = [
  {
    thread: "Deploy preview",
    server: "Studio A",
    action: "Run the preview deployment script",
    time: "Now",
  },
  {
    thread: "Update release notes",
    server: "Studio B",
    action: "Edit CHANGELOG.md",
    time: "5m",
  },
];
const archive = {
  icon: Archive,
  title: "Thread archived",
  detail: "Profile slow startup",
  time: "Now",
};
const permission = {
  icon: ShieldCheck,
  title: "Permission required",
  detail: requests[0].thread + " · " + requests[0].server,
  time: "Now",
};
const copied = {
  icon: CircleCheck,
  title: "Link copied",
  detail: "",
  time: "Now",
};
const initial = [copied, archive, permission];
const initialRecent = [
  archive,
  {
    icon: CircleCheck,
    title: "Build completed",
    detail: "Desktop package · Studio B",
    time: "12m",
  },
  {
    icon: Check,
    title: "Permission granted",
    detail: "Run tests · Studio A",
    time: "23m",
  },
];
const tabs = ["Needs attention", "Recent"];

function Mockup({
  variant,
  topRight,
  panel,
}: {
  variant: "minimal" | "native" | "contextual";
  topRight?: boolean;
  panel?: "attention" | "recent";
}) {
  const center = useRef<HTMLDivElement>(null);
  const [tab, select] = useState(panel === "recent" ? 1 : 0);
  const [pending, setPending] = useState(requests);
  const [review, setReview] = useState<(typeof requests)[number]>();
  const [visible, show] = useState(panel ? [] : initial);
  const [recent, setRecent] = useState(initialRecent);
  const [replay, play] = useState(0);
  const [draft, write] = useState("");
  useEffect(() => {
    if (panel) center.current?.showPopover();
  }, [panel]);
  useEffect(() => {
    if (!replay) return;
    const timers = initial.map((notice, index) =>
      setTimeout(() => {
        show((old) => [...old, notice]);
      }, index * 700),
    );
    return () => timers.forEach(clearTimeout);
  }, [replay]);

  function dismiss(notice: typeof archive) {
    show((old) => old.filter((item) => item !== notice));
  }
  function open(request: (typeof requests)[number]) {
    center.current?.hidePopover();
    setReview(request);
  }
  function resolve(allowed: boolean) {
    if (!review) return;
    setPending(pending.filter((item) => item !== review));
    setRecent([
      {
        icon: allowed ? Check : X,
        title: allowed ? "Permission granted" : "Permission denied",
        detail: review.thread + " · " + review.server,
        time: "Now",
      },
      ...recent,
    ]);
    setReview(undefined);
  }
  function undo() {
    const restored = {
      ...archive,
      icon: ArchiveRestore,
      title: "Thread restored",
    };
    setRecent([restored, ...recent]);
    show(visible.map((item) => (item === archive ? restored : item)));
  }
  const count = pending.length;
  return (
    <div
      className="studio notice-demo"
      data-variant={variant}
      data-top={topRight}
    >
      <WorkspaceShell
        title="Review release checklist"
        action={
          <div className="studio-tools">
            <Button
              className="notice-replay"
              title="Replay notifications"
              aria-label="Replay notifications"
              onClick={() => {
                show([]);
                setPending(requests);
                setRecent(initialRecent);
                play(replay + 1);
              }}
            >
              <RotateCcw aria-hidden />
              <span>Replay</span>
            </Button>
            <Button
              className="notice-bell"
              popoverTarget="notifications"
              aria-label={`Notifications, ${count} pending`}
              title="Notifications"
            >
              <Bell aria-hidden />
              {count > 0 && <span>{count}</span>}
            </Button>
            <div
              className="notice-center"
              id="notifications"
              ref={center}
              popover="auto"
              role="dialog"
              aria-label="Notifications"
            >
              <div className="line">
                <h2>Notifications</h2>
                <IconButton
                  label="Close notifications"
                  icon={X}
                  popoverTarget="notifications"
                  popoverTargetAction="hide"
                />
              </div>
              <div role="tablist" aria-label="Notifications">
                {tabs.map((name, i) => (
                  <Button
                    key={name}
                    id={"notice-tab-" + i}
                    role="tab"
                    aria-selected={tab === i}
                    tabIndex={tab === i ? 0 : -1}
                    aria-controls="notice-list"
                    onClick={() => select(i)}
                    onKeyDown={(e) => {
                      if (
                        !["ArrowLeft", "ArrowRight", "Home", "End"].includes(
                          e.key,
                        )
                      )
                        return;
                      e.preventDefault();
                      const next =
                        e.key === "Home" ? 0 : e.key === "End" ? 1 : 1 - i;
                      select(next);
                      document.getElementById("notice-tab-" + next)?.focus();
                    }}
                  >
                    {name}
                    {i === 0 && count > 0 && <span>{count}</span>}
                  </Button>
                ))}
              </div>
              <div
                id="notice-list"
                role="tabpanel"
                aria-labelledby={"notice-tab-" + tab}
                tabIndex={0}
              >
                {tab === 0 ? (
                  pending.length ? (
                    pending.map((request) => (
                      <Button
                        className="notice-row"
                        key={request.thread}
                        onClick={() => open(request)}
                      >
                        <ShieldCheck aria-hidden />
                        <span>
                          <strong>{request.thread}</strong>
                          <small>{request.action}</small>
                          <small>
                            {request.server} · {request.time}
                          </small>
                        </span>
                        <ChevronRight aria-hidden />
                      </Button>
                    ))
                  ) : (
                    <p className="notice-empty">
                      <BellCheck aria-hidden />
                      Nothing needs your attention.
                    </p>
                  )
                ) : (
                  recent.map(({ icon: Icon, title, detail, time }, i) => (
                    <div className="notice-row" key={i}>
                      <Icon aria-hidden />
                      <span>
                        <strong>{title}</strong>
                        <small>{detail}</small>
                      </span>
                      <time>{time}</time>
                    </div>
                  ))
                )}
              </div>
            </div>
          </div>
        }
        sidebar={
          <div className="studio-threads">
            <h2>Recent threads</h2>
            <div className="item active">
              <span>Review release checklist</span>
              <time>Now</time>
              <small>desktop · Studio A</small>
            </div>
            {requests.map((r) => (
              <Button
                className="item"
                key={r.thread}
                onClick={() => open(r)}
                disabled={!pending.includes(r)}
              >
                <span>{r.thread}</span>
                <time>{r.time}</time>
                <small>desktop · {r.server}</small>
                {pending.includes(r) && <strong>Permission required</strong>}
              </Button>
            ))}
            {recent.some((item) => item.icon === ArchiveRestore) && (
              <div className="item">
                <span>{archive.detail}</span>
                <small>desktop · Studio A</small>
              </div>
            )}
          </div>
        }
      >
        <Session>
          <Conversation
            entries={[
              {
                kind: "prompt",
                text: "What’s left before the desktop release?",
              },
              {
                kind: "reply",
                text: "The installer and rollback tests passed on both platforms. Two checks are still open.\n\n- Verify the signed package on a clean machine.\n- Check the download link in the release notes.",
              },
              { kind: "prompt", text: "Which package should I test first?" },
              {
                kind: "reply",
                text: "Start with the **macOS package**. It includes the new installer. Launch it from a fresh account and check that it opens the workspace without asking for extra permissions.",
              },
            ]}
          />
          <div className="notice-dock">
            <ComposerArea
              meta={
                <span className="line">
                  <Folder />
                  desktop · Studio A
                </span>
              }
            >
              <Composer
                label="Message"
                value={draft}
                change={write}
                placeholder="Ask a follow-up"
                submit={() => {}}
              >
                <strong>Codex</strong>
                <span>GPT-5.4</span>
                <SendButton label="Send" disabled />
              </Composer>
            </ComposerArea>
            <div className="notice-stack" aria-live="polite">
              {visible
                .filter(
                  (item) =>
                    item !== permission || pending.includes(requests[0]),
                )
                .map((item) => {
                  const Icon = item.icon;
                  const action = item === archive || item === permission;
                  return (
                    <div
                      key={item.title}
                      className="notice-toast"
                      data-timed={replay > 0}
                      data-action={action}
                      onAnimationEnd={(e) => {
                        if (e.animationName === "notice-timeout") dismiss(item);
                      }}
                    >
                      <Icon aria-hidden />
                      <span>
                        {item.title}
                        {variant === "contextual" && item.detail && (
                          <small>{item.detail}</small>
                        )}
                      </span>
                      {action && (
                        <Button
                          onClick={
                            item === archive ? undo : () => open(requests[0])
                          }
                        >
                          {item === archive ? "Undo" : "Review"}
                        </Button>
                      )}
                      <IconButton
                        label={"Dismiss " + item.title}
                        icon={X}
                        onClick={() => dismiss(item)}
                      />
                    </div>
                  );
                })}
            </div>
          </div>
        </Session>
        {review && (
          <Panel title="Permission required" close={() => setReview(undefined)}>
            <p>
              {review.thread} · {review.server}
            </p>
            <strong>{review.action}?</strong>
            <FormFooter>
              <Button variant="outlined" onClick={() => resolve(false)}>
                Deny
              </Button>
              <Button variant="action" onClick={() => resolve(true)}>
                Allow once
              </Button>
            </FormFooter>
          </Panel>
        )}
      </WorkspaceShell>
    </div>
  );
}

export const AMinimal = () => <Mockup variant="minimal" />;
export const BNative = () => <Mockup variant="native" />;
export const BNativeTopRight = () => <Mockup variant="native" topRight />;
export const CContextual = () => <Mockup variant="contextual" />;
export const NeedsAttention = () => (
  <Mockup variant="contextual" panel="attention" />
);
export const Recent = () => <Mockup variant="contextual" panel="recent" />;
