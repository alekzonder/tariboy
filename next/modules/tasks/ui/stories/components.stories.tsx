import { useState } from "react";
import { StatusField } from "./states";
import { Avatar, tasks, agents } from "./data";
import { Conversation, type Note } from "./conversation";
import "./tokens.css";
import "./demo.css";
import "./workspace.css";
export default { title: "Tasks/03 Components" };
export function TaskControls() {
  const [task, setTask] = useState(tasks[0]);
  return (
    <div className="catalog tasks-demo work-ledger">
      <div className="examples">
        <h1>Task controls</h1>
        <div className="samples">
          {agents.map((a) => (
            <span className="samples" key={a}>
              <Avatar name={a} />
              {a}
            </span>
          ))}
        </div>
        <div className="task-meta">
          {task.key}
          <StatusField
            task={task}
            rows={tasks}
            disabled={false}
            change={(status) => setTask({ ...task, status })}
          />
        </div>
      </div>
    </div>
  );
}
export function Comment() {
  const [draft, setDraft] = useState("@alice Please check the trace.");
  const [notes, setNotes] = useState<Note[]>([]);
  return (
    <div className="catalog tasks-demo work-ledger">
      <div className="examples">
        <h1>DEV-43</h1>
        <div className="task-detail">
          <Conversation
            taskKey="DEV-43"
            draft={draft}
            setDraft={setDraft}
            notes={notes}
            post={(note) => setNotes([...notes, note])}
            disabled={false}
          />
        </div>
      </div>
    </div>
  );
}
