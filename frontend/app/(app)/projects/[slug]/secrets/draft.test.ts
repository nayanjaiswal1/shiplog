import { describe, expect, it } from "vite-plus/test";
import { defaultModel, draftError } from "./draft";

const limits = { task_tokens: 0, day_tokens: 0, requests_per_minute: 0, models: [] as string[] };

describe("defaultModel", () => {
  it("is the key's first listed model", () => expect(defaultModel({ provider: "codex", limits: { ...limits, models: ["gpt-5", "o4"] } })).toBe("gpt-5"));
  it("is the Claude default without a list", () => expect(defaultModel({ provider: "claude", limits })).toBe("claude-opus-5-5"));
  it("is none for Codex without a list", () => expect(defaultModel({ provider: "codex", limits })).toBeNull());
});

describe("draftError", () => {
  it("tells a paused key from a spent one, by code or by error", () => {
    const paused = draftError({ status: 409, error: "key_paused" });
    const spent = draftError({ status: 409, error: "Day limit reached.", code: "key_limit" });
    expect(paused.field).toBe("key_id");
    expect(spent.field).toBe("key_id");
    expect(paused.message).toContain("paused");
    expect(spent.message).toContain("today");
  });
  it("keeps the parser's errors of draft_invalid", () => {
    const e = draftError({ status: 422, error: "draft_invalid", detail: "services.web.port: required" });
    expect(e.field).toBeUndefined();
    expect(e.detail).toBe("services.web.port: required");
  });
  it("puts a 422 field error on its field", () =>
    expect(draftError({ status: 422, error: "Name a model for this Codex key.", fieldErrors: { model: "Name a model for this Codex key." } })).toEqual({
      field: "model",
      message: "Name a model for this Codex key.",
    }));
  it("gives 429, 502 and 504 their own sentences", () => {
    const messages = [429, 502, 504].map((status) => draftError({ status }).message);
    expect(new Set(messages).size).toBe(3);
    expect(messages[2]).toContain("100 seconds");
  });
  it("falls back to the API's message", () => expect(draftError({ status: 500, error: "Boom." }).message).toBe("Boom."));
});
