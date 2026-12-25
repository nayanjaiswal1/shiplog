import { describe, expect, it } from "vite-plus/test";
import type { TaskAgentEvent, TaskMessage } from "@/lib/types";
import { addEvent, chatItems, chatReducer, EMPTY_CHAT, mergeMessages, parseData, shortInput, switchDividers, switchNote } from "./chat-state";

const ev = (id: number, e: Partial<TaskAgentEvent>): TaskAgentEvent => ({ id, message_id: 1, at: "2026-12-23T10:00:00Z", kind: "message", ...e });
const msg = (id: number, status: TaskMessage["status"], updated: string): TaskMessage => ({
  id,
  body: `prompt ${id}`,
  model: "",
  agent: "claude",
  status,
  reason: "",
  detail: "",
  user: null,
  created_at: "2026-12-23T10:00:00Z",
  started_at: null,
  finished_at: null,
  updated_at: updated,
});

describe("mergeMessages", () => {
  it("keeps one row per id, oldest first, and ignores a stale update", () => {
    const a = mergeMessages([], [msg(2, "queued", "2026-12-23T10:00:01Z"), msg(1, "done", "2026-12-23T10:00:00Z")]);
    expect(a.map((m) => m.id)).toEqual([1, 2]);
    const b = mergeMessages(a, [msg(2, "running", "2026-12-23T10:00:05Z")]);
    expect(b.find((m) => m.id === 2)?.status).toBe("running");
    // A replay after reconnect carries the older row: it must not undo the newer status.
    const c = mergeMessages(b, [msg(2, "queued", "2026-12-23T10:00:01Z")]);
    expect(c.find((m) => m.id === 2)?.status).toBe("running");
  });
});

describe("addEvent", () => {
  it("dedupes replayed events and keeps id order", () => {
    let list: TaskAgentEvent[] = [];
    for (const id of [1, 3, 2, 3, 1]) list = addEvent(list, ev(id, { text: String(id) }));
    expect(list.map((e) => e.id)).toEqual([1, 2, 3]);
    expect(addEvent(list, ev(2, {}))).toBe(list);
  });

  it("returns the same state from the reducer for a duplicate", () => {
    const s1 = chatReducer(EMPTY_CHAT, { type: "event", event: ev(5, { text: "hi" }) });
    expect(chatReducer(s1, { type: "event", event: ev(5, { text: "hi" }) })).toBe(s1);
  });
});

describe("chatItems", () => {
  it("pairs tools by tool_id, merges file chips and hides started", () => {
    const items = chatItems([
      ev(1, { kind: "started", session: "s1" }),
      ev(2, { kind: "message", text: "Editing the header." }),
      ev(3, { kind: "tool_started", tool: "Edit", tool_id: "t1", input: '{"file_path":"/code/app.tsx"}' }),
      ev(4, { kind: "file_changed", path: "app.tsx" }),
      ev(5, { kind: "file_changed", path: "app.css" }),
      ev(6, { kind: "file_changed", path: "app.tsx" }),
      ev(7, { kind: "tool_started", tool: "Bash", tool_id: "t2", input: "npm test" }),
      ev(8, { kind: "tool_finished", tool_id: "t2", output: "1 failed", failed: true }),
      ev(9, { kind: "tool_finished", tool_id: "t1", output: "ok" }),
      ev(10, { kind: "tool_finished", tool_id: "gone", output: "late" }),
      ev(11, { kind: "thinking", text: "hmm" }),
      ev(12, { kind: "turn_finished", usage: { input_tokens: 10, output_tokens: 5, cache_read_tokens: 0, cache_write_tokens: 0, cost_usd: 0.01 } }),
    ]);
    expect(items.map((i) => i.type)).toEqual(["text", "tool", "files", "tool", "tool", "fold", "finished"]);
    expect(items[1]).toMatchObject({ tool: "Edit", output: "ok", done: true, failed: false });
    expect(items[2]).toMatchObject({ paths: ["app.tsx", "app.css"] });
    expect(items[3]).toMatchObject({ tool: "Bash", failed: true, done: true });
    expect(items[4]).toMatchObject({ output: "late", done: true });
  });

  it("leaves an unfinished tool running", () => {
    expect(chatItems([ev(1, { kind: "tool_started", tool: "Bash", tool_id: "x" })])[0]).toMatchObject({ done: false });
  });
});

describe("helpers", () => {
  it("shortInput takes the first line and cuts it", () => {
    expect(shortInput("a\nb")).toBe("a");
    expect(shortInput("x".repeat(100), 10)).toBe(`${"x".repeat(9)}…`);
  });

  it("parseData refuses junk", () => {
    expect(parseData("{")).toBeNull();
    expect(parseData('{"kind":"x"}')).toBeNull();
    expect(parseData('{"id":3}')).toEqual({ id: 3 });
  });
});

describe("agent switch", () => {
  const as = (id: number, agent: TaskMessage["agent"]): TaskMessage => ({ ...msg(id, "done", "2026-12-23T10:00:00Z"), agent });

  it("puts a divider before each message whose agent differs from the previous one", () => {
    const d = switchDividers([as(1, "claude"), as(2, "claude"), as(3, "codex"), as(4, "codex"), as(5, "claude")]);
    expect([...d]).toEqual([
      [3, "Switched to Codex"],
      [5, "Switched to Claude"],
    ]);
  });

  it("puts none before the first message shown or next to a message without an agent", () => {
    expect(switchDividers([as(1, "codex")]).size).toBe(0);
    expect(switchDividers([]).size).toBe(0);
    expect([...switchDividers([as(1, "claude"), as(2, ""), as(3, "codex")])]).toEqual([]);
  });

  it("shows the note only when the chosen agent is another one", () => {
    expect(switchNote("claude", "codex")).toBe("Codex starts a new session. It gets a summary of what happened so far.");
    expect(switchNote("codex", "claude")).toBe("Claude starts a new session. It gets a summary of what happened so far.");
    expect(switchNote("claude", "claude")).toBe("");
    expect(switchNote(undefined, "codex")).toBe("");
  });
});
