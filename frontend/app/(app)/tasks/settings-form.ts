// Task settings in the Start preview form and the template dialog: form values, the settings layer (plan.Partial)
// built from them, the layers a template brings, and the API's 422 field paths mapped back to form fields.
// openspec/changes/m3/contracts.md §3, §5.1, §7 and openspec/changes/m4/contracts.md §1, §3, §8.
import { z } from "zod";
import type { AgentProvider, DataChoice, Runner, RunnerPage, SettingSource, TaskDetail, TaskLimitsView, TaskSettingsLayer, TaskTemplate, TaskType } from "@/lib/types";

/** Some listed runner may take the workspace's tasks: its own, or an install runner while the workspace allows them (contracts m4 §5.3). */
export function hasUsableRunner(runners: Pick<RunnerPage, "items" | "install_runners">): boolean {
  return runners.items.some((r) => !r.shared || runners.install_runners !== false);
}

type RunnerSlots = Pick<Runner, "shared" | "online" | "accepting" | "open_tasks" | "max_tasks" | "max_memory_mib" | "memory_in_use_mib">;

/** Every usable runner that is online and takes tasks is at its task or memory limit; false when there is none. */
export function runnersFull(runners: { items: RunnerSlots[]; install_runners?: boolean }): boolean {
  const taking = runners.items.filter((r) => (!r.shared || runners.install_runners !== false) && r.online && r.accepting);
  return taking.length > 0 && taking.every((r) => r.open_tasks >= r.max_tasks || (r.max_memory_mib > 0 && r.memory_in_use_mib >= r.max_memory_mib));
}

// Bounds of plan.Merge (backend/internal/preview/plan/plan.go).
const MIN_MEMORY_MIB = 256;
const MIN_DISK_MIB = 1024;
export const MAX_ENV = 50;
const MAX_ENV_VALUE = 4096; // bytes
const MAX_ENV_BYTES = 32 << 10; // all values together, as JSON (plan.MaxEnvBytes)
const ENV_NAME = /^[A-Za-z_][A-Za-z0-9_]{0,99}$/;
export const MAX_RULES = 20; // final rules, counting the project's and the template's
const MAX_RULE = 2000; // bytes of one rule
const MAX_RULES_BYTES = 8 << 10; // bytes of all final rules together
const MAX_PROMPT_TEXT = 4 << 10; // bytes of prompt_before and of prompt_after
export const MAX_LABELS = 10;
/** plan.Agents: the first is the built-in default. */
export const AGENTS = ["claude", "codex"] as const satisfies readonly AgentProvider[];
/** plan.ModelRE: "" is the CLI's default. */
const MODEL = /^[A-Za-z0-9._[\]-]{0,100}$/;
/** runnerapi.MinIdleMinutes..MaxIdleMinutes: how long a preview goes without a visit before it sleeps. */
export const MIN_IDLE_MINUTES = 5;
export const MAX_IDLE_MINUTES = 1440;
/** runnerapi.DefaultIdleMinutes: what idle_minutes 0 (a task from before milestone 6) means. */
const DEFAULT_IDLE_MINUTES = 30;
export const IDLE_ERROR = `Use ${MIN_IDLE_MINUTES} to ${MAX_IDLE_MINUTES} minutes.`;

/** A task's idle time in minutes; 0 on a task from before milestone 6 is the default. */
export function idleMinutes(s: { idle_minutes?: number }): number {
  return s.idle_minutes || DEFAULT_IDLE_MINUTES;
}

/** The "Sleep after" input's problem, or "" (empty = not set here). */
export function idleMinutesError(v: string): string {
  const t = v.trim();
  if (!t) return "";
  if (!/^\d+$/.test(t)) return IDLE_ERROR;
  const n = Number(t);
  return n >= MIN_IDLE_MINUTES && n <= MAX_IDLE_MINUTES ? "" : IDLE_ERROR;
}

/** plan.LabelRE. */
export const LABEL = /^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$/;

export type Instance = TaskLimitsView["instance"];

/**
 * The settings part of a form. In the Start dialog the fields start at what the template and project bring
 * (inheritedSettings) and only the fields the user changed are sent. In the template dialog every field starts at
 * NO_OPINION ("" or []), which sends nothing. Memory and disk are text so "" means "no value here".
 * Rules and env rows are this layer's own: rules are added after the inherited ones, env merges by name.
 */
export interface SettingsValues {
  type: TaskType | "";
  data: { postgres: DataChoice | ""; redis: Exclude<DataChoice, "shared"> | ""; minio: DataChoice | "" };
  memory_mib: string;
  disk_mib: string;
  /** Minutes as text; "" = not set here. */
  idle_minutes: string;
  env: { name: string; value: string }[];
  agent: AgentProvider | "";
  model: string;
  rules: { text: string }[];
  prompt_before: string;
  prompt_after: string;
  labels: string[];
}

/** The built-in settings (plan.BuiltIn) as form values: the Start dialog without a template. */
export const EMPTY_SETTINGS: SettingsValues = {
  type: "full",
  data: { postgres: "auto", redis: "auto", minio: "auto" },
  memory_mib: "",
  disk_mib: "",
  idle_minutes: "",
  env: [],
  agent: AGENTS[0],
  model: "",
  rules: [],
  prompt_before: "",
  prompt_after: "",
  labels: [],
};

/** A template layer with nothing set: the template dialog's starting point. */
export const NO_OPINION: SettingsValues = {
  ...EMPTY_SETTINGS,
  type: "",
  data: { postgres: "", redis: "", minio: "" },
  agent: "",
};

/** The "settings" object of POST /api/tasks, /api/tasks/resolve and /api/task-templates: only what is set. */
export type SettingsInput = TaskSettingsLayer;

/** A rule another layer brings, shown read-only above the form's own rules. */
export interface InheritedRule {
  text: string;
  source: Extract<SettingSource, "project" | "template">;
}

const bytes = (s: string) => new TextEncoder().encode(s).length;
const envTooBig = (env: Record<string, string>) => bytes(JSON.stringify(env)) > MAX_ENV_BYTES;
const envTooBigMessage = `Keep all values together under ${MAX_ENV_BYTES / 1024} KiB.`;
const sameList = (a: readonly string[], b: readonly string[]) => a.length === b.length && a.every((x, i) => x === b[i]);
const sortedSet = (xs: readonly string[]) => [...new Set(xs)].sort();

function mib(min: number, max: number | undefined, what: string) {
  return z
    .string()
    .trim()
    .regex(/^\d*$/, `Use a whole number of MiB, or leave it empty for the default ${what}.`)
    .refine((s) => !s || Number(s) >= min, `Use at least ${min} MiB.`)
    .refine((s) => !s || max === undefined || Number(s) <= max, `This instance allows at most ${max} MiB.`);
}

const blankRow = (r: { name: string; value: string }) => !r.name.trim() && !r.value;
const envRecord = (rows: { name: string; value: string }[]) =>
  Object.fromEntries(rows.filter((r) => !blankRow(r)).map((r) => [r.name.trim(), r.value]));
const ruleTexts = (rows: { text: string }[]) => rows.map((r) => r.text.trim()).filter(Boolean);

function textError(s: string, max: number): string {
  if (s.includes("\0")) return "Remove the NUL character.";
  if (bytes(s) > max) return `Keep it under ${max} bytes.`;
  return "";
}

/** Checks the settings as plan.Merge does, so most mistakes show before a request. inherited: rules other layers add. */
export function settingsSchema(instance?: Instance, inherited: readonly string[] = []) {
  const choice = z.enum(["", "auto", "shared", "container"]);
  const text = (max: number) => z.string().superRefine((s, ctx) => {
    const message = textError(s, max);
    if (message) ctx.addIssue({ code: "custom", message });
  });
  return z.object({
    type: z.enum(["", "full", "ui"]),
    data: z.object({ postgres: choice, redis: z.enum(["", "auto", "container"]), minio: choice }),
    memory_mib: mib(MIN_MEMORY_MIB, instance?.max_memory_mib, "memory"),
    disk_mib: mib(MIN_DISK_MIB, instance?.max_disk_mib, "disk"),
    idle_minutes: z.string().superRefine((s, ctx) => {
      const message = idleMinutesError(s);
      if (message) ctx.addIssue({ code: "custom", message });
    }),
    env: z
      .array(z.object({ name: z.string(), value: z.string() }))
      .max(MAX_ENV, `Use at most ${MAX_ENV} values.`)
      .superRefine((rows, ctx) => {
        const seen = new Set<string>();
        rows.forEach((r, i) => {
          if (blankRow(r)) return;
          const name = r.name.trim();
          const bad = (field: "name" | "value", message: string) => ctx.addIssue({ code: "custom", path: [i, field], message });
          if (!ENV_NAME.test(name)) bad("name", "Letters, digits and _, not starting with a digit, at most 100.");
          else if (name.toUpperCase().startsWith("SHIPLOG_")) bad("name", "Names starting with SHIPLOG_ are shiplog's own.");
          else if (seen.has(name)) bad("name", "This name is already set above.");
          seen.add(name);
          if (r.value.includes("\0")) bad("value", "A value cannot contain a NUL character.");
          else if (bytes(r.value) > MAX_ENV_VALUE) bad("value", `Keep it under ${MAX_ENV_VALUE} bytes.`);
        });
        if (envTooBig(envRecord(rows))) ctx.addIssue({ code: "custom", path: [], message: envTooBigMessage });
      }),
    agent: z.enum(["", ...AGENTS]),
    model: z.string().trim().regex(MODEL, "A model name has letters, digits and . _ - [ ] only, at most 100."),
    rules: z.array(z.object({ text: z.string() })).superRefine((rows, ctx) => {
      rows.forEach((r, i) => {
        const message = textError(r.text.trim(), MAX_RULE);
        if (message) ctx.addIssue({ code: "custom", path: [i, "text"], message });
      });
      const all = [...inherited, ...ruleTexts(rows)];
      if (all.length > MAX_RULES) {
        ctx.addIssue({ code: "custom", path: [], message: `Use at most ${MAX_RULES} rules in all, counting the template's and the project's.` });
      } else if (bytes(all.join("")) > MAX_RULES_BYTES) {
        ctx.addIssue({ code: "custom", path: [], message: `Keep all rules together under ${MAX_RULES_BYTES / 1024} KiB, counting the template's and the project's.` });
      }
    }),
    prompt_before: text(MAX_PROMPT_TEXT),
    prompt_after: text(MAX_PROMPT_TEXT),
    labels: z
      .array(z.string().regex(LABEL, "A label has lower-case letters, digits and -, at most 40."))
      .max(MAX_LABELS, `Pick at most ${MAX_LABELS} labels.`),
  });
}

/**
 * The settings layer for what differs from base: base is what the other layers bring (inheritedSettings) in the
 * Start dialog, NO_OPINION in the template dialog. undefined when nothing is set.
 */
export function settingsBody(v: SettingsValues, base: SettingsValues = EMPTY_SETTINGS): SettingsInput | undefined {
  const out: SettingsInput = {};
  if (v.type && v.type !== base.type) out.type = v.type;
  // A UI-only task uses the shared backend's data; the API refuses data choices for it.
  if ((v.type || base.type) !== "ui") {
    const data: NonNullable<SettingsInput["data"]> = {};
    if (v.data.postgres && v.data.postgres !== base.data.postgres) data.postgres = v.data.postgres;
    if (v.data.redis && v.data.redis !== base.data.redis) data.redis = v.data.redis;
    if (v.data.minio && v.data.minio !== base.data.minio) data.minio = v.data.minio;
    if (Object.keys(data).length) out.data = data;
  }
  const memory = v.memory_mib.trim();
  if (memory && memory !== base.memory_mib.trim()) out.memory_mib = Number(memory);
  const disk = v.disk_mib.trim();
  if (disk && disk !== base.disk_mib.trim()) out.disk_mib = Number(disk);
  const idle = v.idle_minutes.trim();
  if (idle && idle !== base.idle_minutes.trim()) out.idle_minutes = Number(idle);
  const env = envRecord(v.env);
  if (Object.keys(env).length) out.env = env;
  if (v.agent && v.agent !== base.agent) out.agent = v.agent;
  // "" is a model too (the CLI's default), so clearing a template's model is sent.
  if (v.model.trim() !== base.model.trim()) out.model = v.model.trim();
  const rules = ruleTexts(v.rules);
  if (rules.length) out.rules = rules;
  if (v.prompt_before.trim() !== base.prompt_before.trim()) out.prompt_before = v.prompt_before.trim();
  if (v.prompt_after.trim() !== base.prompt_after.trim()) out.prompt_after = v.prompt_after.trim();
  // Labels replace the earlier layers' ([] clears them), so a change sends the whole list.
  const labels = sortedSet(v.labels);
  if (!sameList(labels, sortedSet(base.labels))) out.labels = labels;
  return Object.keys(out).length ? out : undefined;
}

/** Form values of a stored layer over base: the template dialog's edit (base NO_OPINION) and inheritedSettings. */
export function layerValues(layer: TaskSettingsLayer, base: SettingsValues = NO_OPINION): SettingsValues {
  return {
    type: layer.type ?? base.type,
    data: {
      postgres: layer.data?.postgres ?? base.data.postgres,
      redis: layer.data?.redis ?? base.data.redis,
      minio: layer.data?.minio ?? base.data.minio,
    },
    memory_mib: layer.memory_mib === undefined ? base.memory_mib : String(layer.memory_mib),
    disk_mib: layer.disk_mib === undefined ? base.disk_mib : String(layer.disk_mib),
    idle_minutes: layer.idle_minutes === undefined ? base.idle_minutes : String(layer.idle_minutes),
    env: [...base.env, ...Object.entries(layer.env ?? {}).map(([name, value]) => ({ name, value }))],
    agent: layer.agent ?? base.agent,
    model: layer.model ?? base.model,
    rules: [...base.rules, ...(layer.rules ?? []).map((text) => ({ text }))],
    prompt_before: layer.prompt_before ?? base.prompt_before,
    prompt_after: layer.prompt_after ?? base.prompt_after,
    labels: layer.labels ? sortedSet(layer.labels) : base.labels,
  };
}

/**
 * The layers a task gets before its own, in merge order (contracts m4 §3.2): the project's default template when
 * it is not the chosen one, then the chosen template.
 */
export function templateLayers(templates: readonly TaskTemplate[], chosen: string): { source: InheritedRule["source"]; template: TaskTemplate }[] {
  const pick = templates.find((t) => t.id === chosen);
  const def = templates.find((t) => t.is_default && t.project !== null);
  return [
    ...(def && def.id !== chosen ? [{ source: "project" as const, template: def }] : []),
    ...(pick ? [{ source: "template" as const, template: pick }] : []),
  ];
}

/**
 * What the other layers bring, as the Start dialog's base values (built-in, then each layer). Their rules and env
 * are not form rows: rules show read-only with their source and env merges on the server.
 */
export function inheritedSettings(layers: ReturnType<typeof templateLayers>): { base: SettingsValues; rules: InheritedRule[] } {
  let base = EMPTY_SETTINGS;
  const rules: InheritedRule[] = [];
  for (const { source, template } of layers) {
    base = layerValues({ ...template.settings, rules: undefined, env: undefined }, base);
    for (const text of template.settings.rules ?? []) if (text.trim()) rules.push({ text: text.trim(), source });
  }
  return { base, rules };
}

/**
 * Moves form values from one base to another when the template changes: a field the user left at the old base
 * follows the new one, a field the user changed keeps the change. Rules and env rows are the user's own and stay.
 */
export function rebase(v: SettingsValues, from: SettingsValues, to: SettingsValues): SettingsValues {
  const keep = <T>(cur: T, old: T, next: T) => (cur === old ? next : cur);
  return {
    ...v,
    type: keep(v.type, from.type, to.type),
    data: {
      postgres: keep(v.data.postgres, from.data.postgres, to.data.postgres),
      redis: keep(v.data.redis, from.data.redis, to.data.redis),
      minio: keep(v.data.minio, from.data.minio, to.data.minio),
    },
    memory_mib: keep(v.memory_mib, from.memory_mib, to.memory_mib),
    disk_mib: keep(v.disk_mib, from.disk_mib, to.disk_mib),
    idle_minutes: keep(v.idle_minutes, from.idle_minutes, to.idle_minutes),
    agent: keep(v.agent, from.agent, to.agent),
    model: keep(v.model, from.model, to.model),
    prompt_before: keep(v.prompt_before, from.prompt_before, to.prompt_before),
    prompt_after: keep(v.prompt_after, from.prompt_after, to.prompt_after),
    labels: sameList(sortedSet(v.labels), sortedSet(from.labels)) ? to.labels : v.labels,
  };
}

/** What a duplicate starts with (contracts m4 §8 Duplicate). */
export interface DuplicatePrefill {
  project: string;
  repo: string;
  ref: string;
  /** "" when the task had none, a deleted one, or a built-in it no longer names; the dialog drops an id it does not list. */
  template: string;
  /** The settings whose source is "task". */
  layer: TaskSettingsLayer;
  prompt: string;
}

/**
 * The first message is prompt_before, the prompt and prompt_after joined with blank lines (contracts m4 §3.2).
 * Each text is removed only when it is exactly there, so a prompt the user wrote is never cut.
 */
export function stripPrompt(body: string, before: string, after: string): string {
  let out = body;
  if (before && out.startsWith(`${before}\n\n`)) out = out.slice(before.length + 2);
  if (after && out.endsWith(`\n\n${after}`)) out = out.slice(0, -(after.length + 2));
  return out;
}

/**
 * Prefill for /tasks?new=1&from=<id>: project, repo, ref, the template when it still exists, the settings fields
 * whose source is "task", and the prompt of the first message without the template's texts.
 */
export function duplicatePrefill(task: TaskDetail, firstMessage: string): DuplicatePrefill | null {
  if (!task.project) return null;
  const { settings: s, sources } = task;
  const mine = (key: string) => sources[key] === "task";
  const layer: TaskSettingsLayer = {};
  if (mine("type")) layer.type = s.type;
  const data: NonNullable<TaskSettingsLayer["data"]> = {};
  if (mine("data.postgres")) data.postgres = s.data.postgres;
  if (mine("data.redis")) data.redis = s.data.redis;
  if (mine("data.minio")) data.minio = s.data.minio;
  if (Object.keys(data).length) layer.data = data;
  if (mine("memory_mib")) layer.memory_mib = s.memory_mib;
  if (mine("disk_mib")) layer.disk_mib = s.disk_mib;
  if (mine("idle_minutes") && s.idle_minutes) layer.idle_minutes = s.idle_minutes;
  const env = Object.fromEntries(Object.entries(s.env ?? {}).filter(([name]) => mine(`env.${name}`)));
  if (Object.keys(env).length) layer.env = env;
  if (mine("agent")) layer.agent = s.agent;
  if (mine("model")) layer.model = s.model;
  const rules = (s.rules ?? []).filter((_, i) => mine(`rules.${i}`));
  if (rules.length) layer.rules = rules;
  if (mine("prompt_before")) layer.prompt_before = s.prompt_before;
  if (mine("prompt_after")) layer.prompt_after = s.prompt_after;
  if (mine("labels")) layer.labels = s.labels ?? [];
  return {
    project: task.project.slug,
    repo: task.repo,
    ref: task.ref,
    template: task.template?.id ?? "",
    layer,
    prompt: firstMessage ? stripPrompt(firstMessage, s.prompt_before ?? "", s.prompt_after ?? "") : "",
  };
}

/** Form paths of the Start dialog that take an API field error (§5.1, plan.FieldError.Field); the API's paths are the form's. */
export const START_PATHS = [
  "project",
  "repo",
  "ref",
  "template",
  "title",
  "prompt",
  "key",
  "settings",
  "settings.type",
  "settings.data",
  "settings.data.postgres",
  "settings.data.redis",
  "settings.data.minio",
  "settings.env",
  "settings.memory_mib",
  "settings.disk_mib",
  "settings.idle_minutes",
  "settings.agent",
  "settings.model",
  "settings.rules",
  "settings.prompt_before",
  "settings.prompt_after",
  "settings.labels",
] as const;

/** "must be at least 256" → "Must be at least 256." */
function sentence(s: string): string {
  const t = s.trim();
  const head = t.charAt(0).toUpperCase() + t.slice(1);
  return !head || /[.!?]$/.test(head) ? head : `${head}.`;
}

/**
 * Splits a 422's fields into errors for form inputs (in form order) and messages with no input, which the
 * form shows as its own error. Unknown paths are never dropped. "settings.env.<NAME>" goes to the env list.
 */
export function mapFieldErrors<P extends string = (typeof START_PATHS)[number]>(
  fields: Record<string, string> | undefined,
  paths: readonly P[] = START_PATHS as unknown as readonly P[],
): { inputs: [P, string][]; other: string[] } {
  const foldEnv = (paths as readonly string[]).includes("settings.env");
  const all: Record<string, string> = {};
  for (const [path, message] of Object.entries(fields ?? {})) {
    if (foldEnv && path.startsWith("settings.env.")) all["settings.env"] ??= `${path.slice("settings.env.".length)}: ${message}`;
    else all[path] = message;
  }
  const inputs: [P, string][] = [];
  const other: string[] = [];
  for (const path of paths) if (all[path]) inputs.push([path, sentence(all[path])]);
  for (const [path, message] of Object.entries(all)) {
    if (!(paths as readonly string[]).includes(path) && message) other.push(sentence(message));
  }
  return { inputs, other };
}

/** True when a mapped error belongs to the Settings section, so it opens. */
export const isSettingsPath = (p: string) => p === "settings" || p.startsWith("settings.");

// Request-body check at the server-action boundary: the shape plan.ParseLayer accepts, nothing more.
const choice = z.enum(["auto", "shared", "container"]);
const boundedText = (max: number) => z.string().refine((s) => !textError(s, max));
export const settingsInputSchema = z
  .object({
    type: z.enum(["full", "ui"]).optional(),
    data: z.object({ postgres: choice.optional(), redis: z.enum(["auto", "container"]).optional(), minio: choice.optional() }).strict().optional(),
    env: z
      .record(z.string().regex(ENV_NAME), z.string().max(MAX_ENV_VALUE))
      .refine((e) => Object.keys(e).length <= MAX_ENV)
      .refine((e) => !envTooBig(e), envTooBigMessage)
      .optional(),
    memory_mib: z.number().int().min(MIN_MEMORY_MIB).max(16777216).optional(),
    disk_mib: z.number().int().min(MIN_DISK_MIB).max(16777216).optional(),
    idle_minutes: z.number().int().min(MIN_IDLE_MINUTES).max(MAX_IDLE_MINUTES).optional(),
    agent: z.enum(AGENTS).optional(),
    model: z.string().regex(MODEL).optional(),
    rules: z.array(boundedText(MAX_RULE).refine((s) => s.trim() !== "")).max(MAX_RULES).optional(),
    prompt_before: boundedText(MAX_PROMPT_TEXT).optional(),
    prompt_after: boundedText(MAX_PROMPT_TEXT).optional(),
    labels: z.array(z.string().regex(LABEL)).max(MAX_LABELS).optional(),
  })
  .strict();
