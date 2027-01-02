import { describe, expect, it } from "vite-plus/test";
import type { TaskSettings, TaskSources } from "@/lib/types";
import { EMPTY_SETTINGS } from "../settings-form";
import { formatSeconds, mergeFiles, settingsDiff } from "./compare";

const settings = (s: Partial<TaskSettings>): TaskSettings => ({
  type: "full",
  data: { postgres: "auto", redis: "auto", minio: "auto" },
  env: {},
  memory_mib: 4096,
  disk_mib: 10240,
  agent: "claude",
  model: "",
  rules: [],
  prompt_before: EMPTY_SETTINGS.prompt_before,
  prompt_after: "",
  labels: [],
  idle_minutes: 30,
  ...s,
});

describe("mergeFiles", () => {
  it("joins both sides by path and marks one-sided files with 0", () => {
    expect(mergeFiles([{ path: "b.ts", changes: 2 }, { path: "a.ts", changes: 1 }], [{ path: "b.ts", changes: 5 }, { path: "c.ts", changes: 1 }])).toEqual([
      { path: "a.ts", a: 1, b: 0 },
      { path: "b.ts", a: 2, b: 5 },
      { path: "c.ts", a: 0, b: 1 },
    ]);
  });
});

describe("settingsDiff", () => {
  it("lists only differing fields with their sources, including rules and env on one side", () => {
    const a = { settings: settings({ type: "ui", rules: ["R"], env: { X: "1" } }), sources: { type: "template", "rules.0": "template", "env.X": "task" } as TaskSources };
    const b = { settings: settings({ model: "opus" }), sources: { model: "task" } as TaskSources };
    expect(settingsDiff(a, b).map((d) => [d.key, d.a, d.b, d.aSource, d.bSource])).toEqual([
      ["type", "UI only", "Full stack", "template", "built_in"],
      ["model", "Agent's default", "opus", "built_in", "task"],
      ["env.X", "1", "Not set", "task", ""],
      ["rules.0", "R", "Not set", "template", ""],
    ]);
  });

  it("is empty for equal settings", () => {
    expect(settingsDiff({ settings: settings({}), sources: {} }, { settings: settings({}), sources: {} })).toEqual([]);
  });
});

describe("formatSeconds", () => {
  it("reads as seconds, minutes or hours", () => {
    expect([formatSeconds(42), formatSeconds(312), formatSeconds(7260)]).toEqual(["42 s", "5 min 12 s", "2 h 1 min"]);
  });
});
