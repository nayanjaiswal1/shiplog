import { describe, expect, it } from "vite-plus/test";
import { formatMinutes } from "./labels";
import { ASK_DELETE_AFTER_MS, asleepLabel, sleptTooLong, WAKING_DETAIL } from "./sleep";

describe("asleep labels", () => {
  it("says Asleep, or Waking up while the runner starts it again", () => {
    expect(asleepLabel("asleep", "")).toBe("Asleep");
    expect(asleepLabel("asleep", WAKING_DETAIL)).toBe("Waking up");
    expect(asleepLabel("asleep", "Something else")).toBe("Asleep");
    expect(asleepLabel("ready", WAKING_DETAIL)).toBeUndefined();
  });
});

describe("14-day rule", () => {
  const now = Date.parse("2027-01-15T12:00:00Z");
  const since = (ms: number) => new Date(now - ms).toISOString();

  it("asks from 14 days asleep on, not a moment before", () => {
    expect(sleptTooLong({ state: "asleep", asleep_since: since(ASK_DELETE_AFTER_MS) }, now)).toBe(true);
    expect(sleptTooLong({ state: "asleep", asleep_since: since(ASK_DELETE_AFTER_MS + 1) }, now)).toBe(true);
    expect(sleptTooLong({ state: "asleep", asleep_since: since(ASK_DELETE_AFTER_MS - 1000) }, now)).toBe(false);
  });

  it("never asks for an awake task or a missing or unreadable time", () => {
    expect(sleptTooLong({ state: "ready", asleep_since: since(30 * 86400000) }, now)).toBe(false);
    expect(sleptTooLong({ state: "asleep", asleep_since: null }, now)).toBe(false);
    expect(sleptTooLong({ state: "asleep", asleep_since: "soon" }, now)).toBe(false);
  });
});

describe("formatMinutes", () => {
  it("writes minutes, hours, or both", () => {
    expect(formatMinutes(30)).toBe("30 min");
    expect(formatMinutes(120)).toBe("2 h");
    expect(formatMinutes(90)).toBe("1 h 30 min");
    expect(formatMinutes(1440)).toBe("24 h");
  });
});
