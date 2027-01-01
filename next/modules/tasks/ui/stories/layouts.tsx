import { Ledger, Rank } from "../src/layouts";
import { useState, type ReactNode } from "react";
import {
  ChevronDown,
  ChevronLeft,
  ChevronRight,
  CornerDownRight,
  ListTree,
  UserRoundPlus,
} from "lucide-react";
import { Button, IconButton, Panel, Select } from "@tariboy/design-system";
import { type Task, Status, agents, Avatar } from "./data";
import "./layouts.css";

type LayoutProps = {
  concept: "A" | "B" | "C";
  tasks: Task[];
  selected?: Task;
  open: (key: string, from?: string) => void;
  returning: boolean;
  close: () => void;
  detail: ReactNode;
  footer?: ReactNode;
  detailed?: boolean;
};

function Board({
  tasks,
  selected,
  open,
  close,
  detail,
  returning,
}: LayoutProps) {
  const [lane, setLane] = useState("All");
  const names = ["", ...agents];
  const visible = tasks.some((task) => task.assignee === lane) ? lane : "All";
  return (
    <div className="task-board">
      <div className="lane-switch" role="group" aria-label="Show assignments">
        <Button aria-pressed={visible === "All"} onClick={() => setLane("All")}>
          All <span>{tasks.length}</span>
        </Button>
        {names.map((name) => (
          <Button
            key={name}
            aria-pressed={visible === name}
            disabled={!tasks.some((task) => task.assignee === name)}
            onClick={() => setLane(name)}
          >
            {name || "Unassigned"}
            <span>{tasks.filter((task) => task.assignee === name).length}</span>
          </Button>
        ))}
      </div>
      <div className="agent-lanes" data-all={visible === "All"}>
        {names.map((name) => {
          const items = tasks.filter((task) => task.assignee === name);
          return (
            <section
              key={name}
              data-visible={visible === "All" || visible === name}
            >
              <h2>
                <Avatar name={name} />
                {name || "Unassigned"}
                <span>{items.length}</span>
              </h2>
              {items.map((task) => (
                <div key={task.key} className="lane-task">
                  <Button
                    className="lane-open"
                    data-task={task.key}
                    onClick={() => open(task.key)}
                  >
                    <span className="queue-key">
                      {task.key}
                      <Rank priority={task.priority} />
                    </span>
                    <span className="queue-title">{task.title}</span>
                    <span className="lane-action">
                      <Status status={task.status} />
                      {!task.assignee && (
                        <span>
                          <UserRoundPlus aria-hidden />
                          Assign
                        </span>
                      )}
                    </span>
                  </Button>
                  {task.parent && (
                    <Button
                      className="lane-parent"
                      data-parent-for={task.key}
                      aria-label={"Parent " + task.parent + " for " + task.key}
                      onClick={() => open(task.parent!, task.key)}
                    >
                      <CornerDownRight aria-hidden />
                      Parent {task.parent}
                    </Button>
                  )}
                </div>
              ))}
              {!items.length && <p>No tasks here</p>}
            </section>
          );
        })}
      </div>
      {selected && (
        <Panel
          side
          title="Task details"
          close={() => {
            if (!returning && visible !== "All") setLane(selected.assignee);
            close();
          }}
        >
          {detail}
        </Panel>
      )}
    </div>
  );
}

export function Layout(props: LayoutProps) {
  const { concept, tasks, selected, open, detail } = props;
  if (concept === "A") return <Ledger {...props} />;
  if (concept === "B") return <Board {...props} />;
  const index = tasks.findIndex((task) => task.key === selected?.key);
  const next = tasks[index + 1];
  return (
    <div className="task-focus">
      <nav aria-label="Queue navigation">
        <label>
          <ListTree aria-hidden />
          Jump to task
          <ChevronDown aria-hidden />
          <Select
            aria-label="Jump to task"
            value={selected?.key}
            onChange={(event) => open(event.target.value)}
            options={tasks.map((task) => ({
              value: task.key,
              label: [task.key, task.title, task.status].join(" · "),
            }))}
          />
        </label>
        <span>
          {index + 1} of {tasks.length}
        </span>
        <IconButton
          label="Previous task"
          icon={ChevronLeft}
          disabled={index <= 0}
          onClick={() => open(tasks[index - 1].key)}
        />
        <Button
          className="focus-next"
          title="Next task"
          disabled={!next}
          onClick={() => open(next.key)}
        >
          {next && (
            <span>
              Next <span className="queue-key">{next.key}</span>{" "}
              <Status status={next.status} />
            </span>
          )}
          <ChevronRight aria-hidden />
        </Button>
      </nav>
      <div key={selected?.key}>{detail}</div>
    </div>
  );
}
