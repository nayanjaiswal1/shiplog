import { describe, expect, it } from "vite-plus/test";
import type { TaskDetail, TaskTemplate } from "@/lib/types";
import {
  duplicatePrefill,
  EMPTY_SETTINGS,
  hasUsableRunner,
  IDLE_ERROR,
  idleMinutes,
  idleMinutesError,
  inheritedSettings,
  layerValues,
  mapFieldErrors,
  NO_OPINION,
  rebase,
  runnersFull,
  settingsBody,
  settingsInputSchema,
  settingsSchema,
  stripPrompt,
  templateLayers,
  type SettingsValues,
} from "./settings-form";

const form = (v: Partial<SettingsValues>): SettingsValues => ({ ...EMPTY_SETTINGS, ...v });
const instance = { default_memory_mib: 4096, max_memory_mib: 8192, default_disk_mib: 10240, max_disk_mib: 20480, max_queued: 20 };

describe("settingsBody", () => {
  it("sends nothing for the defaults", () => {
    expect(settingsBody(EMPTY_SETTINGS)).toBeUndefined();
  });

  it("sends only what changed, with numbers and env as an object", () => {
    const body = settingsBody(
      form({
        data: { postgres: "container", redis: "auto", minio: "shared" },
        memory_mib: " 2048 ",
        disk_mib: "",
        env: [
          { name: " FLAG ", value: "on" },
          { name: "", value: "" },
          { name: "EMPTY", value: "" },
        ],
      }),
    );
    expect(body).toEqual({ data: { postgres: "container", minio: "shared" }, memory_mib: 2048, env: { FLAG: "on", EMPTY: "" } });
    expect(settingsInputSchema.safeParse(body).success).toBe(true);
  });

  it("drops data choices for a UI-only task", () => {
    expect(settingsBody(form({ type: "ui", data: { postgres: "container", redis: "container", minio: "shared" } }))).toEqual({ type: "ui" });
  });
});

describe("settingsSchema", () => {
  const check = settingsSchema(instance);
  const issues = (v: SettingsValues) => {
    const r = check.safeParse(v);
    return r.success ? [] : r.error.issues.map((i) => `${i.path.join(".")}: ${i.message}`);
  };

  it("accepts the defaults and blank env rows", () => {
    expect(issues(form({ env: [{ name: "", value: "" }] }))).toEqual([]);
  });

  it("checks memory and disk against the minimum and the instance ceiling", () => {
    expect(issues(form({ memory_mib: "100" }))).toEqual(["memory_mib: Use at least 256 MiB."]);
    expect(issues(form({ memory_mib: "9000" }))).toEqual(["memory_mib: This instance allows at most 8192 MiB."]);
    expect(issues(form({ disk_mib: "1.5" }))[0]).toMatch(/^disk_mib: Use a whole number/);
    // Without an instance only the minimum applies; the API cuts to its ceiling.
    expect(settingsSchema().safeParse(form({ memory_mib: "999999" })).success).toBe(true);
  });

  it("puts env errors on the row and field", () => {
    expect(
      issues(
        form({
          env: [
            { name: "1BAD", value: "" },
            { name: "SHIPLOG_TOKEN", value: "" },
            { name: "A", value: "x" },
            { name: "A", value: "y" },
            { name: "B", value: "a\0b" },
            { name: "C", value: "é".repeat(2049) },
          ],
        }),
      ).map((i) => i.split(":")[0]),
    ).toEqual(["env.0.name", "env.1.name", "env.3.name", "env.4.value", "env.5.value"]);
  });

  it("refuses more than 50 env rows", () => {
    const env = Array.from({ length: 51 }, (_, i) => ({ name: `V${i}`, value: "" }));
    expect(issues(form({ env }))).toEqual(["env: Use at most 50 values."]);
  });

  it("refuses env values that fit alone but not together", () => {
    const env = Array.from({ length: 20 }, (_, i) => ({ name: `V${i}`, value: "a".repeat(4000) }));
    expect(issues(form({ env }))).toEqual(["env: Keep all values together under 32 KiB."]);
    expect(settingsInputSchema.safeParse(settingsBody(form({ env }))).success).toBe(false);
    expect(issues(form({ env: env.slice(0, 7) }))).toEqual([]);
  });
});

describe("mapFieldErrors", () => {
  it("maps API paths to inputs in form order and keeps unknown ones", () => {
    expect(
      mapFieldErrors({
        "settings.memory_mib": "must be at least 256",
        ref: "Branch not found.",
        "settings.data.postgres": "cannot use the shared server: this runner has no shared Postgres",
        something: "is wrong",
      }),
    ).toEqual({
      inputs: [
        ["ref", "Branch not found."],
        ["settings.data.postgres", "Cannot use the shared server: this runner has no shared Postgres."],
        ["settings.memory_mib", "Must be at least 256."],
      ],
      other: ["Is wrong."],
    });
  });

  it("handles no fields", () => {
    expect(mapFieldErrors(undefined)).toEqual({ inputs: [], other: [] });
  });

  it("places template, rules and labels errors and folds env.<NAME> into the env list", () => {
    expect(
      mapFieldErrors({
        template: "No such template for this project.",
        "settings.labels": "No runner has all of these labels: gpu.",
        "settings.rules": "at most 20 rules in all",
        "settings.env.API": "names starting with SHIPLOG_ are kept for shiplog",
      }).inputs,
    ).toEqual([
      ["template", "No such template for this project."],
      ["settings.env", "API: names starting with SHIPLOG_ are kept for shiplog."],
      ["settings.rules", "At most 20 rules in all."],
      ["settings.labels", "No runner has all of these labels: gpu."],
    ]);
  });

  it("takes the template dialog's own paths", () => {
    expect(mapFieldErrors({ name: "A template with this name already exists here.", prompt: "x" }, ["name", "description"] as const)).toEqual({
      inputs: [["name", "A template with this name already exists here."]],
      other: ["X."],
    });
  });
});

const tpl = (id: string, settings: TaskTemplate["settings"], extra: Partial<TaskTemplate> = {}): TaskTemplate => ({
  id,
  name: id,
  description: "",
  project: { slug: "mf", name: "MindForge" },
  settings,
  is_default: false,
  builtin: false,
  created_by: null,
  created_at: "",
  updated_at: "",
  can_edit: true,
  ...extra,
});

describe("settings with a template", () => {
  const def = tpl("def", { memory_mib: 2048, rules: ["Project rule."], labels: ["gpu"] }, { is_default: true });
  const ui = tpl("ui", { type: "ui", rules: ["Reuse components.", "  "], prompt_before: "Context.", model: "opus" }, { project: null });
  const all = [def, ui];

  it("layers the project default before the chosen template, and not twice", () => {
    expect(templateLayers(all, "ui").map((l) => [l.source, l.template.id])).toEqual([
      ["project", "def"],
      ["template", "ui"],
    ]);
    expect(templateLayers(all, "def").map((l) => [l.source, l.template.id])).toEqual([["template", "def"]]);
    expect(templateLayers(all, "")).toHaveLength(1);
  });

  it("starts the form at what the layers bring and shows their rules with sources", () => {
    const { base, rules } = inheritedSettings(templateLayers(all, "ui"));
    expect(base).toMatchObject({ type: "ui", memory_mib: "2048", model: "opus", prompt_before: "Context.", labels: ["gpu"], rules: [], env: [] });
    expect(rules).toEqual([
      { text: "Project rule.", source: "project" },
      { text: "Reuse components.", source: "template" },
    ]);
  });

  it("sends only what the user changed from the template's values", () => {
    const { base } = inheritedSettings(templateLayers(all, "ui"));
    expect(settingsBody(base, base)).toBeUndefined();
    const changed: SettingsValues = { ...base, type: "full", model: "", labels: [], prompt_after: " Done. ", rules: [{ text: " Mine. " }, { text: "" }] };
    const body = settingsBody(changed, base);
    // "" clears the template's model; [] clears its labels; the rules are added after the inherited ones.
    expect(body).toEqual({ type: "full", model: "", labels: [], prompt_after: "Done.", rules: ["Mine."] });
    expect(settingsInputSchema.safeParse(body).success).toBe(true);
  });

  it("counts the inherited rules against the limit", () => {
    const inherited = Array.from({ length: 19 }, (_, i) => `rule ${i}`);
    const two = { ...EMPTY_SETTINGS, rules: [{ text: "a" }, { text: "b" }] };
    expect(settingsSchema(undefined, inherited).safeParse(two).success).toBe(false);
    expect(settingsSchema(undefined, inherited).safeParse({ ...two, rules: [{ text: "a" }] }).success).toBe(true);
  });

  it("keeps the user's changes when the template changes and moves the rest", () => {
    const from = inheritedSettings(templateLayers(all, "")).base;
    const to = inheritedSettings(templateLayers(all, "ui")).base;
    const edited = { ...from, disk_mib: "4096", rules: [{ text: "Mine." }] };
    const moved = rebase(edited, from, to);
    expect(moved).toMatchObject({ type: "ui", model: "opus", disk_mib: "4096", rules: [{ text: "Mine." }] });
  });

  it("builds a template layer: empty fields are not set", () => {
    expect(settingsBody(NO_OPINION, NO_OPINION)).toBeUndefined();
    const v = layerValues({ type: "full", data: { postgres: "container" }, labels: [], rules: ["R."], env: { A: "1" } });
    expect(settingsBody(v, NO_OPINION)).toEqual({ type: "full", data: { postgres: "container" }, rules: ["R."], env: { A: "1" } });
  });
});

describe("duplicate", () => {
  it("strips the template's text around the prompt only when it is exactly there", () => {
    expect(stripPrompt("Before.\n\nFix it.\n\nAfter.", "Before.", "After.")).toBe("Fix it.");
    expect(stripPrompt("Fix it.", "Before.", "After.")).toBe("Fix it.");
    expect(stripPrompt("Before. Fix it.", "Before.", "")).toBe("Before. Fix it.");
    expect(stripPrompt("Fix it.\n\nAfter.", "", "After.")).toBe("Fix it.");
  });

  const task = {
    project: { slug: "mf", name: "MindForge" },
    repo: "acme/web",
    ref: "main",
    template: { id: "builtin:ui-change", name: "UI change" },
    settings: {
      ...EMPTY_SETTINGS,
      type: "ui",
      data: { postgres: "auto", redis: "auto", minio: "auto" },
      memory_mib: 4096,
      disk_mib: 10240,
      env: { MINE: "1", THEIRS: "2" },
      model: "opus",
      rules: ["Template rule.", "My rule."],
      prompt_before: "Context.",
      prompt_after: "",
      labels: ["gpu"],
    },
    sources: {
      type: "template",
      memory_mib: "built_in",
      "env.MINE": "task",
      "env.THEIRS": "project",
      model: "task",
      "rules.0": "template",
      "rules.1": "task",
      prompt_before: "template",
      labels: "task",
    },
  } as unknown as TaskDetail;

  it("copies only the settings whose source is the task, and the stripped prompt", () => {
    expect(duplicatePrefill(task, "Context.\n\nMake it green.")).toEqual({
      project: "mf",
      repo: "acme/web",
      ref: "main",
      template: "builtin:ui-change",
      layer: { env: { MINE: "1" }, model: "opus", rules: ["My rule."], labels: ["gpu"] },
      prompt: "Make it green.",
    });
  });

  it("has no prefill for a task of a deleted project, and no template for a deleted one", () => {
    expect(duplicatePrefill({ ...task, project: null }, "")).toBeNull();
    expect(duplicatePrefill({ ...task, template: { id: "", name: "Gone" } }, "")?.template).toBe("");
  });
});

describe("hasUsableRunner", () => {
  const own = { shared: false } as never;
  const shared = { shared: true } as never;
  it("counts install runners only while the workspace allows them", () => {
    expect(hasUsableRunner({ items: [], install_runners: true })).toBe(false);
    expect(hasUsableRunner({ items: [shared], install_runners: false })).toBe(false);
    expect(hasUsableRunner({ items: [shared], install_runners: true })).toBe(true);
    expect(hasUsableRunner({ items: [own, shared], install_runners: false })).toBe(true);
  });
});

describe("runnersFull", () => {
  const free = { shared: false, online: true, accepting: true, open_tasks: 0, max_tasks: 1, max_memory_mib: 4096, memory_in_use_mib: 0 };
  const full = { ...free, open_tasks: 1 };
  it("is true only when every runner that could take a task is at a limit", () => {
    expect(runnersFull({ items: [full] })).toBe(true);
    expect(runnersFull({ items: [{ ...free, max_tasks: 5, memory_in_use_mib: 4096 }] })).toBe(true);
    expect(runnersFull({ items: [full, free] })).toBe(false);
    expect(runnersFull({ items: [{ ...free, max_memory_mib: 0, memory_in_use_mib: 9000 }] })).toBe(false);
  });
  it("ignores runners that take no tasks", () => {
    expect(runnersFull({ items: [] })).toBe(false);
    expect(runnersFull({ items: [{ ...full, online: false }] })).toBe(false);
    expect(runnersFull({ items: [full, { ...free, accepting: false }] })).toBe(true);
    expect(runnersFull({ items: [full, { ...free, shared: true }], install_runners: false })).toBe(true);
  });
});

describe("idle minutes", () => {
  it("accepts 5 to 1440 whole minutes, or empty", () => {
    for (const ok of ["", " ", "5", "30", "1440", " 60 "]) expect(idleMinutesError(ok)).toBe("");
    for (const bad of ["4", "0", "1441", "-5", "2.5", "1e3", "ten"]) expect(idleMinutesError(bad)).toBe(IDLE_ERROR);
    expect(IDLE_ERROR).toBe("Use 5 to 1440 minutes.");
  });

  it("puts the error on the field and sends a changed value as a number", () => {
    const r = settingsSchema().safeParse(form({ idle_minutes: "3" }));
    expect(r.success).toBe(false);
    if (!r.success) expect(r.error.issues.map((i) => i.path.join("."))).toEqual(["idle_minutes"]);
    expect(settingsBody(form({ idle_minutes: "45" }))).toEqual({ idle_minutes: 45 });
    expect(settingsBody(form({ idle_minutes: "45" }), form({ idle_minutes: "45" }))).toBeUndefined();
    expect(settingsInputSchema.safeParse({ idle_minutes: 1441 }).success).toBe(false);
    expect(settingsInputSchema.safeParse({ idle_minutes: 5 }).success).toBe(true);
  });

  it("reads a template's value and treats 0 from before milestone 6 as the default", () => {
    expect(layerValues({ idle_minutes: 90 }).idle_minutes).toBe("90");
    expect(idleMinutes({ idle_minutes: 0 })).toBe(30);
    expect(idleMinutes({ idle_minutes: 120 })).toBe(120);
  });
});
