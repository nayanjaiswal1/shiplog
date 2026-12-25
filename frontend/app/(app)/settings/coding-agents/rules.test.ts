import { describe, expect, it } from "vite-plus/test";
import type { AgentKey } from "@/lib/types";
import { fieldErrors, KEY_RULES, limitsSchema, limitsSummary, MODEL_PATTERN, newKeySchema, promptError, usableKeys } from "./rules";

const key = (id: string, paused: boolean, projects: AgentKey["projects"]): AgentKey => ({
  id,
  name: id,
  provider: "claude",
  scope: "workspace",
  owner: null,
  last4: "abcd",
  paused,
  limits: { task_tokens: 0, day_tokens: 0, requests_per_minute: 0, models: [] },
  projects,
  used_today: 0,
  can_manage: true,
  created_at: "",
  updated_at: "",
});

describe("key rules", () => {
  it("accepts a Claude key and refuses spaces, short and foreign keys", () => {
    const claude = KEY_RULES.claude.pattern;
    expect(claude.test(`sk-ant-${"a".repeat(20)}`)).toBe(true);
    expect(claude.test("sk-ant-short")).toBe(false);
    expect(claude.test(`sk-ant-${"a".repeat(10)} ${"b".repeat(10)}`)).toBe(false);
    expect(claude.test(`sk-proj-${"a".repeat(20)}`)).toBe(false);
    expect(claude.test(`sk-ant-${"a".repeat(294)}`)).toBe(false); // 301 bytes
  });

  it("checks an OpenAI key by its own prefix when the provider is Codex", () => {
    const codex = KEY_RULES.codex.pattern;
    expect(codex.test(`sk-proj-${"a".repeat(20)}`)).toBe(true);
    expect(codex.test("sk-short")).toBe(false);
    expect(codex.test(`pk-${"a".repeat(20)}`)).toBe(false);
    expect(codex.test(`sk-ant-api03-${"a".repeat(20)}`)).toBe(false);
    const base = { name: "k", scope: "personal", limits: { task_tokens: 0, day_tokens: 0, requests_per_minute: 0, models: [] }, projects: null };
    expect(newKeySchema.safeParse({ ...base, provider: "codex", value: `sk-proj-${"a".repeat(20)}` }).success).toBe(true);
    const r = newKeySchema.safeParse({ ...base, provider: "claude", value: `sk-proj-${"a".repeat(20)}` });
    expect(r.success).toBe(false);
    if (!r.success) expect(fieldErrors(r.error)).toEqual({ value: KEY_RULES.claude.message });
  });

  it("checks models as the backend does", () => {
    expect(MODEL_PATTERN.test("claude-sonnet-4-5[1m]")).toBe(true);
    expect(MODEL_PATTERN.test("bad model")).toBe(false);
    expect(limitsSchema.safeParse({ task_tokens: 0, day_tokens: 0, requests_per_minute: 0, models: ["a", "a"] }).success).toBe(false);
    expect(limitsSchema.safeParse({ task_tokens: 1e12 + 1, day_tokens: 0, requests_per_minute: 0, models: [] }).success).toBe(false);
  });

  it("maps zod issues to API field names", () => {
    const r = newKeySchema.safeParse({ name: " ", scope: "personal", provider: "claude", value: "x", limits: { task_tokens: -1, day_tokens: 0, requests_per_minute: 0, models: ["ok", "bad model"] }, projects: [] });
    expect(r.success).toBe(false);
    if (r.success) return;
    expect(Object.keys(fieldErrors(r.error)).sort()).toEqual(["limits.models", "limits.task_tokens", "name", "projects", "value"]);
  });

  it("counts the prompt in bytes", () => {
    expect(promptError("  ")).not.toBe("");
    expect(promptError("é".repeat(16 * 1024))).toBe(""); // 32 KiB exactly
    expect(promptError(`${"é".repeat(16 * 1024)}x`)).not.toBe("");
  });

  it("summarises limits and filters usable keys", () => {
    expect(limitsSummary({ task_tokens: 200000, day_tokens: 0, requests_per_minute: 50, models: ["m"] })).toBe("200K tokens per task, 50 requests per minute, only m");
    const keys = [key("all", false, null), key("paused", true, null), key("web", false, [{ slug: "web", name: "Web" }])];
    expect(usableKeys(keys, "web").map((k) => k.id)).toEqual(["all", "web"]);
    expect(usableKeys(keys, "api").map((k) => k.id)).toEqual(["all"]);
    expect(usableKeys(keys, undefined).map((k) => k.id)).toEqual(["all"]);
    const codex = { ...key("codex", false, null), provider: "codex" as const };
    expect(usableKeys([...keys, codex], "web", "codex").map((k) => k.id)).toEqual(["codex"]);
    expect(usableKeys([...keys, codex], "web", "claude").map((k) => k.id)).toEqual(["all", "web"]);
  });
});
