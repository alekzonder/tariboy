import { type Task, assignees as options } from "../src/data";
export { type Task, Status, Avatar, priorities } from "../src/data";
export function rank(a: Task, b: Task) {
  return (
    a.priority.localeCompare(b.priority) ||
    Number(BigInt(a.importance ?? 0) - BigInt(b.importance ?? 0))
  );
}

export const agents = ["alice", "ben", "mira"];
export const assignees = options(agents);
export const tasks: Task[] = [
  {
    queue: "DEV",
    key: "DEV-42",
    importance: 1,
    priority: "P0",
    status: "Waiting for subtasks",
    assignee: "mira",
    title: "Prevent duplicate runs on reconnect",
    description:
      "A lost reply can leave two runs for the same request. Verify the fix with a dropped connection before closing this task.",
  },
  {
    queue: "DEV",
    key: "DEV-43",
    importance: 2,
    parent: "DEV-42",
    priority: "P0",
    status: "Open",
    assignee: "",
    title: "Test a lost start reply",
    description:
      "Drop the reply after the server accepts a run. Reconnect and verify that only one run exists.",
  },
  {
    queue: "DEV",
    key: "DEV-44",
    importance: 3,
    parent: "DEV-42",
    priority: "P0",
    status: "In progress",
    assignee: "ben",
    title: "Reuse the original request ID",
    description:
      "Keep the request ID across reconnects so the server can recognize a repeated start.",
  },
  {
    queue: "DEV",
    key: "DEV-45",
    importance: 4,
    parent: "DEV-42",
    priority: "P0",
    status: "Done",
    assignee: "alice",
    title: "Reproduce the duplicate run",
    description:
      "Capture both run IDs and the order of events in a local test.",
  },
  {
    queue: "DEV",
    key: "DEV-39",
    importance: 3,
    priority: "P1",
    status: "In progress",
    assignee: "alice",
    title: "Restore unsent drafts",
    description:
      "Restore the draft when the same account reconnects to the same server.",
  },
  {
    queue: "DEV",
    key: "DEV-41",
    importance: 2,
    priority: "P1",
    status: "Waiting",
    assignee: "ben",
    title: "Confirm the retry limit",
    description:
      "Check the retry limit with the operator before changing the default.",
  },
  {
    queue: "DEV",
    key: "DEV-46",
    importance: 1,
    priority: "P1",
    status: "Open",
    assignee: "",
    title: "Flag stale run details",
    description: "Show when the last update arrived while a server is offline.",
  },
  {
    queue: "DEV",
    key: "DEV-38",
    priority: "P2",
    status: "Open",
    assignee: "mira",
    title: "Review reconnect messages",
    description:
      "Check that each message explains which actions are available offline.",
  },
  {
    queue: "DEV",
    key: "DEV-47",
    priority: "P2",
    status: "In progress",
    assignee: "ben",
    title: "Trim noisy connection logs",
    description:
      "Keep the first failure and the recovery event for each outage.",
  },
  {
    queue: "DEV",
    key: "DEV-48",
    priority: "P3",
    status: "Open",
    assignee: "",
    title: "Document the recovery steps",
    description:
      "Add a short example showing how to check a run after losing a reply.",
  },
  {
    queue: "OPS",
    key: "OPS-8",
    priority: "P1",
    status: "Open",
    assignee: "",
    title: "Verify the staging backup",
    description:
      "Restore the latest snapshot on a disposable host and check the queue history.",
  },
  {
    queue: "OPS",
    key: "OPS-9",
    priority: "P2",
    status: "In progress",
    assignee: "ben",
    title: "Rotate the test certificates",
    description:
      "Verify access from staging after replacing the client certificate.",
  },
];

export const discussion = [
  [
    "alice",
    "10:14",
    "I reproduced this by dropping the reply just after the server accepted the run. Both runs used the same prompt but had different request IDs.",
  ],
  [
    "mira",
    "10:27",
    "Ben is updating the client. We still need someone to test the lost reply after that change lands.",
  ],
];
