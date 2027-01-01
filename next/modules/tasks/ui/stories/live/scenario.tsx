import { useState, useRef, useEffect, useCallback } from "react";
import {
  Check,
  Pause,
  Play,
  RotateCcw,
  Send,
  StepForward,
  Unplug,
  Wifi,
  WifiOff,
} from "lucide-react";
import { rank, tasks } from "../data";
import { Views } from "./views";
import "./tokens.css";
import "./scenario.css";

type Concept = "A" | "B" | "C";
const target = "DEV-39";
const labels = [
  "Ready",
  "DEV-39 changed from In progress to Waiting.",
  "alice commented on DEV-39.",
  "DEV-39 moved up from #7 to #5.",
  "alice marked DEV-39 as Done.",
];
const demoSocket = location.origin === "http://127.0.0.1:6017";
function useDemo() {
  const [step, display] = useState(1);
  const [cursor, seek] = useState(1);
  const [state, setState] = useState<
    "Live" | "Offline" | "Syncing" | "Unavailable"
  >(demoSocket ? "Syncing" : "Live");
  const [playing, play] = useState(false);
  const [attempt, retry] = useState(0);
  const channel = useRef<WebSocket | null>(null);
  const paused = useRef(false);
  useEffect(() => {
    if (!demoSocket) return;
    const socket = new WebSocket("ws://127.0.0.1:6017/demo-events");
    channel.current = socket;
    socket.onmessage = ({ data }) => {
      if (paused.current || !/^[0-4]$/.test(data)) return;
      display(Number(data));
      seek(Number(data));
      if (data === "4") play(false);
      setState("Live");
    };
    socket.onclose = () => {
      setState("Unavailable");
      play(false);
    };
    return () => {
      socket.onmessage = null;
      socket.onclose = null;
      socket.close();
      channel.current = null;
    };
  }, [attempt]);
  const next = useCallback(() => {
    if (cursor >= 4) return;
    seek(cursor + 1);
    if (channel.current) channel.current.send("next");
    else if (!paused.current) display(cursor + 1);
  }, [cursor]);
  useEffect(() => {
    if (!playing) return;
    if (cursor === 4) {
      play(false);
      return;
    }
    if (demoSocket) return;
    // The portable file replays the same actor without a network connection.
    const timer = setTimeout(next, 3500);
    return () => clearTimeout(timer);
  }, [playing, cursor, next]);
  const busy = state === "Syncing";
  const failed = state === "Unavailable";
  function restart() {
    play(false);
    seek(0);
    paused.current = false;
    if (demoSocket) {
      setState("Syncing");
      channel.current?.send("restart");
    } else {
      display(0);
      setState("Live");
    }
  }
  function toggle() {
    play(false);
    if (failed) {
      seek(1);
      paused.current = false;
      setState("Syncing");
      retry((v) => v + 1);
      return;
    }
    paused.current = !paused.current;
    if (paused.current) {
      channel.current?.send("pause");
      setState("Offline");
    } else if (channel.current) {
      setState("Syncing");
      channel.current.send("resume");
    } else {
      display(cursor);
      setState("Live");
    }
  }
  const offline = state === "Offline" || failed;
  const controls = (
    <div className="lt-controls" role="group" aria-label="Demo controls">
      <strong>
        Demo <span>· {demoSocket ? "WebSocket" : "Sample data"}</span>
      </strong>
      <output aria-live="off">{cursor}/4</output>
      <button
        aria-label={playing ? "Pause" : "Play demo"}
        title={playing ? "Pause" : "Play demo"}
        onClick={() => {
          channel.current?.send(playing ? "stop" : "play");
          play(!playing);
        }}
        disabled={state !== "Live" || cursor === 4}
      >
        {playing ? <Pause /> : <Play />}
      </button>
      <button
        className="lt-next"
        disabled={busy || failed || cursor === 4}
        onClick={() => {
          play(false);
          next();
        }}
      >
        <StepForward />
        Next event
      </button>
      <button disabled={busy} onClick={toggle}>
        {offline ? <Wifi /> : <Unplug />}
        {failed ? "Retry" : offline ? "Reconnect" : "Disconnect"}
      </button>
      <button
        aria-label="Restart"
        title="Restart"
        onClick={restart}
        disabled={busy || failed}
      >
        <RotateCcw />
      </button>
    </div>
  );
  return { state, controls, step };
}

function rowsAt(step: number) {
  return tasks
    .filter((t) => t.queue === "DEV")
    .map((t) =>
      t.key === target
        ? {
            ...t,
            status: step === 4 ? "Done" : step >= 1 ? "Waiting" : "In progress",
            importance: step >= 3 ? 1 : 3,
          }
        : t,
    )
    .sort(rank);
}

function Note({
  author,
  time,
  text,
}: {
  author: string;
  time: string;
  text: string;
}) {
  return (
    <div className="lt-note">
      <span aria-hidden="true">{author[0].toUpperCase()}</span>
      <div>
        <b>{author}</b>
        <time>{time}</time>
        <p>{text}</p>
      </div>
    </div>
  );
}

export function LiveTasks({ concept }: { concept: Concept }) {
  const { step, state, controls } = useDemo();
  const [key, open] = useState(target);
  const rows = rowsAt(step);
  const selected = rows.find((t) => t.key === key)!;
  const [drafts, setDrafts] = useState<Record<string, string>>({});
  const [notes, setNotes] = useState<Record<string, string[]>>({});
  const text = drafts[key] ?? "";
  const ready = state === "Live";
  const update = (value: string) => setDrafts((d) => ({ ...d, [key]: value }));
  const discussion = (
    <section aria-label="Discussion" className="lt-discussion">
      <h3>Discussion</h3>
      {key === target && (
        <>
          <Note
            author="ben"
            time="10:24"
            text="The draft is back after a reload. Can you check what happens after signing in again?"
          />
          {step >= 2 && (
            <Note
              author="alice"
              time="10:32"
              text="I need a test account to check the sign-in flow. The draft stays in this tab for now."
            />
          )}
          {step >= 4 && (
            <Note
              author="alice"
              time="10:34"
              text="Verified with a test account. The draft survives sign-in and clears once the message is sent."
            />
          )}
        </>
      )}
      {key === "DEV-42" && (
        <Note
          author="mira"
          time="10:27"
          text="The retry is ready. Please check the lost reply case before we close this."
        />
      )}
      {key !== target && key !== "DEV-42" && !notes[key]?.length && (
        <p>No comments yet.</p>
      )}
      {notes[key]?.map((note, i) => (
        <Note key={i} author="You" time="Just now" text={note} />
      ))}
      <form
        onSubmit={(e) => {
          e.preventDefault();
          if (!ready || !text.trim()) return;
          setNotes((n) => ({ ...n, [key]: [...(n[key] ?? []), text.trim()] }));
          update("");
        }}
      >
        <textarea
          rows={2}
          placeholder="Write a comment…"
          aria-label={"Comment on " + key}
          value={text}
          onChange={(e) => update(e.target.value)}
        />
        <div>
          <span>
            {!ready ? "Sending paused" : text.trim() ? "Draft · " + key : ""}
          </span>
          <button disabled={!ready || !text.trim()}>
            <Send />
            Post comment
          </button>
        </div>
      </form>
    </section>
  );
  return (
    <div className="live-tasks" data-concept={concept} data-step={step}>
      <div className="lt-head">
        <svg viewBox="0 0 32 32" width="26" height="26" aria-hidden="true">
          <rect width="32" height="32" rx="7" fill="currentColor" />
          <circle cx="16" cy="7.5" r="2.1" fill="white" />
          <path
            d="M7 12Q16 17 25 12 M16 16V24"
            fill="none"
            stroke="white"
            strokeWidth="3.5"
            strokeLinecap="round"
          />
        </svg>
        <b>Tariboy</b>
        <span>Studio A</span>
        <strong>Tasks</strong>
        <div role="status" data-state={state}>
          {ready ? <Check /> : <WifiOff />}
          {state}
          <span className="lt-info">
            {ready
              ? labels[step]
              : state === "Syncing"
                ? "Checking latest changes"
                : "Showing last known data"}
          </span>
        </div>
      </div>
      <Views {...{ concept, rows, step, selected, open, discussion }} />
      {controls}
    </div>
  );
}
