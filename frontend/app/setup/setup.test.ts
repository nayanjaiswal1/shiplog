import { describe, expect, it } from "vite-plus/test";
import { ORG_PATTERN, appSettingsURL, callbackErrorMessage, manifestError, tokenFromHash } from "./setup";

describe("tokenFromHash", () => {
  it("reads the token install.sh prints", () => expect(tokenFromHash("#token=abc123")).toBe("abc123"));
  it("works without the #", () => expect(tokenFromHash("token=abc")).toBe("abc"));
  it("ignores other fragment keys", () => expect(tokenFromHash("#x=1&token=t0k&y=2")).toBe("t0k"));
  it("decodes percent escapes", () => expect(tokenFromHash("#token=a%2Bb")).toBe("a+b"));
  it.each(["", "#", "#tok=abc", "#token="])("none: %s", (h) => expect(tokenFromHash(h)).toBe(""));
});

describe("ORG_PATTERN mirrors the API", () => {
  it.each(["acme", "a", "Acme-Inc", `a${"b".repeat(38)}`])("ok: %s", (o) => expect(ORG_PATTERN.test(o)).toBe(true));
  it.each(["", "-acme", "acme_inc", "ac me", `a${"b".repeat(39)}`])("bad: %s", (o) => expect(ORG_PATTERN.test(o)).toBe(false));
});

describe("callbackErrorMessage", () => {
  it("has its own sentence per code", () => {
    const codes = ["state", "conversion", "exists", "closed"];
    const messages = new Set(codes.map(callbackErrorMessage));
    expect(messages.size).toBe(codes.length);
    expect(messages.has(callbackErrorMessage("other"))).toBe(false);
  });
});

describe("manifestError", () => {
  it("puts a wrong token on the token field", () => expect(manifestError(403, { error: "bad_token" }).field).toBe("token"));
  it("reads the code field too", () => expect(manifestError(403, { error: "Wrong token.", code: "bad_token" }).field).toBe("token"));
  it("says setup is closed on 409", () => expect(manifestError(409, { error: "setup_closed" })).toEqual({ message: expect.stringContaining("already done") }));
  it("puts the API's org message on the org field", () =>
    expect(manifestError(422, { error: "validation failed", fields: { org: "Use a GitHub login." } })).toEqual({ field: "org", message: "Use a GitHub login." }));
  it("asks to wait on 429", () => expect(manifestError(429, {}).message).toContain("Wait a minute"));
  it("blames the server on 5xx", () => expect(manifestError(502, {}).message).toContain("server"));
});

describe("appSettingsURL", () => {
  const app = { slug: "shiplog-ab12cd", html_url: "https://github.com/apps/shiplog-ab12cd", owner_login: "acme", owner_type: "User" as const, created_at: "" };
  it("user App", () => expect(appSettingsURL(app)).toBe("https://github.com/settings/apps/shiplog-ab12cd"));
  it("org App", () => expect(appSettingsURL({ ...app, owner_type: "Organization" })).toBe("https://github.com/organizations/acme/settings/apps/shiplog-ab12cd"));
  it("keeps a GitHub Enterprise origin", () =>
    expect(appSettingsURL({ ...app, html_url: "https://ghe.example.com/github-apps/shiplog-ab12cd" })).toBe("https://ghe.example.com/settings/apps/shiplog-ab12cd"));
});
