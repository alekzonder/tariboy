import type { AgentView } from "@/types";

export type AgentPolicy = "restart" | "stop";

export interface AgentCreateDraft {
  image: string;
  name: string;
  cwd: string;
  createCwd: boolean;
  /** The daemon picks the folder: the request carries an empty cwd. */
  managedFolder: boolean;
  harness: string;
  model: string;
  effort: string;
  interactive: boolean;
  startNow: boolean;
  intervalS: string;
  timeoutS: string;
  hardTimeoutS: string;
  onTimeout: AgentPolicy;
  onError: AgentPolicy;
  maxIdleIterations: string;
  aiStallTimeoutS: string;
  userPrompt: string;
  envText: string;
  capabilities: string[];
  messagesBatch: string;
  messagesMaxQueue: string;
  goalEnabled: boolean;
  goalWaitCustomerTimeoutS: string;
  goalDeliveryCooldownS: string;
  group: string;
  alias: string;
  notes: string;
  color: string;
}

export function newAgentDraft(image = ""): AgentCreateDraft {
  return {
    image,
    name: "",
    cwd: "",
    createCwd: false,
    managedFolder: false,
    harness: "",
    model: "",
    effort: "",
    interactive: true,
    startNow: true,
    intervalS: "0",
    timeoutS: "7200",
    hardTimeoutS: "10800",
    onTimeout: "restart",
    onError: "restart",
    maxIdleIterations: "0",
    aiStallTimeoutS: "1800",
    userPrompt: "",
    envText: "{}",
    capabilities: [],
    messagesBatch: "10",
    messagesMaxQueue: "100",
    goalEnabled: true,
    goalWaitCustomerTimeoutS: "300",
    goalDeliveryCooldownS: "60",
    group: "",
    alias: "",
    notes: "",
    color: "",
  };
}

export function cloneAgentDraft(source: AgentView): AgentCreateDraft {
  if (
    source.configured_cwd === undefined ||
    source.messages_batch === undefined ||
    source.messages_max_queue === undefined ||
    source.goal_enabled === undefined ||
    source.goal_wait_customer_timeout_s === undefined ||
    source.goal_delivery_cooldown_s === undefined ||
    source.ai_stall_timeout_s === undefined
  ) {
    throw new Error("Update the source host before making a complete clone");
  }
  return {
    image: source.image,
    name: "",
    cwd: source.configured_cwd,
    createCwd: false,
    managedFolder: source.configured_cwd === "",
    harness: source.harness,
    model: source.model,
    effort: source.effort,
    interactive: source.interactive,
    startNow: source.enabled ?? false,
    intervalS: String(source.interval_s),
    timeoutS: String(source.timeout_s),
    hardTimeoutS: String(source.hard_timeout_s),
    onTimeout: source.on_timeout === "stop" ? "stop" : "restart",
    onError: source.on_error === "stop" ? "stop" : "restart",
    maxIdleIterations: String(source.max_idle_iterations),
    aiStallTimeoutS: String(source.ai_stall_timeout_s),
    userPrompt: source.user_prompt,
    envText: JSON.stringify(source.env, null, 2),
    capabilities: [...source.capabilities],
    messagesBatch: String(source.messages_batch),
    messagesMaxQueue: String(source.messages_max_queue),
    goalEnabled: source.goal_enabled,
    goalWaitCustomerTimeoutS: String(source.goal_wait_customer_timeout_s),
    goalDeliveryCooldownS: String(source.goal_delivery_cooldown_s),
    group: source.group ?? "",
    alias: source.alias,
    notes: source.notes,
    color: source.color ?? "",
  };
}
