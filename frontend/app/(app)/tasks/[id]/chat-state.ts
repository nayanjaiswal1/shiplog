// The chat's data: messages and their agent events as the SSE stream and "Show earlier" deliver them.
// Everything here is idempotent, because a reconnect replays events and messages already shown.
import type { AgentProvider, TaskAgentEvent, TaskMessage } from "@/lib/types";
import { AGENT_NAME } from "../labels";

type ChatState = {
  /** Oldest first (ids grow with time). */
  messages: TaskMessage[];
  /** Per message id, in event id order. */
  events: Record<number, TaskAgentEvent[]>;
};

export const EMPTY_CHAT: ChatState = { messages: [], events: {} };

type ChatAction = { type: "messages"; items: TaskMessage[] } | { type: "event"; event: TaskAgentEvent };

export function chatReducer(state: ChatState, action: ChatAction): ChatState {
  switch (action.type) {
    case "messages":
      return { ...state, messages: mergeMessages(state.messages, action.items) };
    case "event": {
      const list = state.events[action.event.message_id] ?? [];
      const next = addEvent(list, action.event);
      return next === list ? state : { ...state, events: { ...state.events, [action.event.message_id]: next } };
    }
  }
}

/** Messages by id; an update replaces the stored one unless it is older (by updated_at). Oldest first. */
export function mergeMessages(list: TaskMessage[], incoming: TaskMessage[]): TaskMessage[] {
  const byId = new Map(list.map((m) => [m.id, m]));
  for (const m of incoming) {
    const old = byId.get(m.id);
    if (!old || Date.parse(m.updated_at) >= Date.parse(old.updated_at)) byId.set(m.id, m);
  }
  return [...byId.values()].sort((a, b) => a.id - b.id);
}

/** Inserts e in id order; the same list when e is already there. */
export function addEvent(list: TaskAgentEvent[], e: TaskAgentEvent): TaskAgentEvent[] {
  const last = list.at(-1);
  if (!last || last.id < e.id) return [...list, e];
  if (list.some((x) => x.id === e.id)) return list;
  return [...list, e].sort((a, b) => a.id - b.id);
}

export type ChatItem =
  | { type: "text"; id: number; text: string }
  | { type: "fold"; id: number; label: "Thinking" | "Raw output"; text: string }
  | { type: "tool"; id: number; tool: string; input: string; output: string; failed: boolean; done: boolean }
  | { type: "files"; id: number; paths: string[] }
  | { type: "finished"; id: number; text: string; failed: boolean; usage: TaskAgentEvent["usage"] }
  | { type: "error"; id: number; text: string };

/**
 * One message's events as rows: tool_started and tool_finished paired by tool_id into one row,
 * consecutive file_changed merged into one set of chips, started hidden.
 */
export function chatItems(events: TaskAgentEvent[]): ChatItem[] {
  const items: ChatItem[] = [];
  const tools = new Map<string, Extract<ChatItem, { type: "tool" }>>();
  for (const e of events) {
    switch (e.kind) {
      case "started":
        break;
      case "message":
        if (e.text) items.push({ type: "text", id: e.id, text: e.text });
        break;
      case "thinking":
        if (e.text) items.push({ type: "fold", id: e.id, label: "Thinking", text: e.text });
        break;
      case "raw":
        items.push({ type: "fold", id: e.id, label: "Raw output", text: e.text ?? "" });
        break;
      case "tool_started": {
        const row = { type: "tool" as const, id: e.id, tool: e.tool ?? "Tool", input: e.input ?? "", output: "", failed: false, done: false };
        items.push(row);
        if (e.tool_id) tools.set(e.tool_id, row);
        break;
      }
      case "tool_finished": {
        const row = e.tool_id ? tools.get(e.tool_id) : undefined;
        if (row) {
          row.output = e.output ?? "";
          row.failed = Boolean(e.failed);
          row.done = true;
        } else {
          // Its start came before the events this page has.
          items.push({ type: "tool", id: e.id, tool: e.tool ?? "Tool", input: e.input ?? "", output: e.output ?? "", failed: Boolean(e.failed), done: true });
        }
        break;
      }
      case "file_changed": {
        if (!e.path) break;
        const prev = items.at(-1);
        if (prev?.type === "files") {
          if (!prev.paths.includes(e.path)) prev.paths.push(e.path);
        } else items.push({ type: "files", id: e.id, paths: [e.path] });
        break;
      }
      case "turn_finished":
        items.push({ type: "finished", id: e.id, text: e.text ?? "", failed: Boolean(e.failed), usage: e.usage });
        break;
      case "error":
        items.push({ type: "error", id: e.id, text: e.text ?? "The agent reported an error." });
        break;
    }
  }
  return items;
}

/** The first line of a tool's input, cut to n characters, for the folded row. */
export function shortInput(input: string, n = 80): string {
  const line = input.trim().split("\n", 1)[0] ?? "";
  return line.length > n ? `${line.slice(0, n - 1)}…` : line;
}

/** True while a message is queued or running. */
export function busy(messages: TaskMessage[]): boolean {
  return messages.some((m) => m.status === "queued" || m.status === "running");
}

/** Parses an SSE data field; null when it is not the expected object. */
export function parseData<T extends { id: number }>(data: unknown): T | null {
  if (typeof data !== "string") return null;
  try {
    const v = JSON.parse(data) as unknown;
    return v && typeof v === "object" && typeof (v as { id?: unknown }).id === "number" ? (v as T) : null;
  } catch {
    return null;
  }
}

/**
 * The divider before each message (contracts m6 §3.3): "Switched to Codex" when its agent differs from the
 * previous message's. The first message shown, and a message or neighbour with no agent, get none. Oldest first.
 */
export function switchDividers(messages: TaskMessage[]): Map<number, string> {
  const out = new Map<number, string>();
  let prev: TaskMessage["agent"] | undefined;
  for (const m of messages) {
    if (prev && m.agent && prev !== m.agent) out.set(m.id, `Switched to ${AGENT_NAME[m.agent]}`);
    prev = m.agent;
  }
  return out;
}

/** The composer's note when the chosen agent is not the task's current one; "" otherwise. */
export function switchNote(current: AgentProvider | undefined, chosen: AgentProvider): string {
  if (!current || current === chosen) return "";
  return `${AGENT_NAME[chosen]} starts a new session. It gets a summary of what happened so far.`;
}
