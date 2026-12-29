import {
  useContext,
  useLayoutEffect,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { createPortal } from "react-dom";
import { ArrowLeft, ChevronDown, History, MessagesSquare } from "lucide-react";
import { Button } from "@tariboy/design-system";
import { AgentInspector, HistoryList, RunDetails } from "./history";
import { agentState, type AgentRow } from "./activity";
import "./thread.css";
import "./inspector.css";

type Section = "Threads" | "Runs" | "Details" | "Logs";

export function useAgentHistory() {
  const [section, setSection] = useState<Section>("Threads");
  const [run, setRun] = useState<string>();
  const [visible, show] = useState(false);
  const title = useRef<HTMLButtonElement>(null);
  const active = useRef<HTMLButtonElement>(null);
  const back = useRef<HTMLButtonElement>(null);
  function open(tab: Section, id?: string) {
    if (id) setRun(id);
    setSection(tab);
    show(true);
    requestAnimationFrame(() =>
      (tab === "Threads" || tab === "Runs" ? active : back).current?.focus(),
    );
  }
  function close() {
    show(false);
    title.current?.focus();
  }
  return {
    section,
    setSection,
    run,
    setRun,
    visible,
    title,
    active,
    back,
    open,
    close,
  };
}

type Props = {
  row: AgentRow;
  selected?: string;
  history: ReturnType<typeof useAgentHistory>;
  view: (id?: string) => void;
};

function Inspector({ row, selected, history, view }: Props) {
  const [threads, pageThreads] = useState<string[]>([]);
  const [runs, pageRuns] = useState<string[]>([]);
  const [attempt, retry] = useState(0);
  const { section, setSection, run, setRun, active, back, close } = history;
  const tab = section === "Threads" ? "Threads" : "Runs";
  const {
    serverId,
    value: { agent },
  } = row;
  const target = { serverId, name: agent.name };
  const source = useRef<HTMLButtonElement>(null);
  const details = section === "Details" || section === "Logs";
  const previous = useRef(section);
  useLayoutEffect(() => {
    if (details) back.current?.focus();
    else if (previous.current === "Details" || previous.current === "Logs") {
      const row = source.current;
      if (section === "Runs" && row?.isConnected) row.focus();
      else active.current?.focus();
      source.current = null;
    }
    previous.current = section;
  }, [section, details]);

  function goBack() {
    if (section === "Logs") setSection("Details");
    else if (section === "Details") setSection("Runs");
    else close();
  }
  function reload() {
    retry((n) => n + 1);
    (details ? back : active).current?.focus();
  }
  const panel = (
    <div
      role="complementary"
      className="thread-inspector"
      aria-label="History"
      onKeyDown={(event) => {
        if (event.key === "Escape") {
          event.stopPropagation();
          goBack();
        }
      }}
    >
      <div className="history-tabs" role="group" aria-label="Agent history">
        {(["Threads", "Runs"] as const).map((name) => (
          <Button
            key={name}
            ref={name === tab ? active : undefined}
            aria-pressed={tab === name}
            onClick={() => setSection(name)}
          >
            {name === "Threads" ? (
              <MessagesSquare aria-hidden />
            ) : (
              <History aria-hidden />
            )}
            {name}
          </Button>
        ))}
      </div>
      <div hidden={details} className="inspect-list">
        <HistoryList
          key={attempt}
          {...target}
          retry={reload}
          runs={tab === "Runs"}
          selected={tab === "Threads" ? selected : undefined}
          cursor={tab === "Runs" ? runs : threads}
          move={tab === "Runs" ? pageRuns : pageThreads}
          select={
            tab === "Runs"
              ? (id, button) => {
                  source.current = button;
                  setRun(id);
                  setSection("Details");
                }
              : view
          }
        />
      </div>
      {details && run && (
        <div
          className="inspect-run"
          data-logs={section === "Logs"}
          key={section}
        >
          <Button ref={back} onClick={goBack}>
            <ArrowLeft aria-hidden />
            {section === "Logs" ? "Run details" : "Back to runs"}
          </Button>
          <RunDetails
            key={attempt}
            {...target}
            id={run}
            logs={section === "Logs"}
            view={view}
            retry={reload}
            toggle={() => setSection("Logs")}
          />
        </div>
      )}
    </div>
  );
  const targetNode = useContext(AgentInspector)?.target;
  return targetNode ? (
    createPortal(panel, targetNode)
  ) : (
    <div className="history-dock">{panel}</div>
  );
}

export function AgentLayout({
  title,
  past,
  live,
  controls,
  children,
  ...props
}: Props & {
  title: string;
  past: boolean;
  live: boolean;
  controls: ReactNode;
  children: ReactNode;
}) {
  const { row, history } = props;
  const state = row.stale ? "Stale" : agentState(row);
  const side = !useContext(AgentInspector)?.target;
  return (
    <div className="agent-work agent-thread agent-layout" data-live={live}>
      <div className="agent-frame" data-history={side && history.visible}>
        <div className="agent-chat">
          <div className="agent-bar">
            <div className="agent-title">
              <Button
                ref={history.title}
                className="thread-switch"
                title={title}
                aria-label={"Threads: " + title}
                aria-description="Open thread history"
                onClick={() => history.open("Threads")}
              >
                <span className="agent-topic">
                  <strong>{title}</strong>
                  <ChevronDown aria-hidden />
                </span>
              </Button>
              {!past && (
                <small className="agent-state" data-value={state}>
                  {state}
                </small>
              )}
            </div>
            {controls}
          </div>
          {side && (
            <div className="history-mode" role="group" aria-label="View">
              <Button aria-pressed={!history.visible} onClick={history.close}>
                Thread
              </Button>
              <Button
                aria-pressed={history.visible}
                onClick={() => history.open(history.section)}
              >
                History
              </Button>
            </div>
          )}
          {children}
        </div>
        <Inspector {...props} />
      </div>
    </div>
  );
}
