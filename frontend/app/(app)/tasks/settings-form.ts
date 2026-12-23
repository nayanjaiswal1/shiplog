// Task settings in the Start preview form: form values, the request body (plan.Partial) built from them,
// and the API's 422 field paths mapped back to form fields. openspec/changes/m3/contracts.md §3, §5.1, §7.
import { z } from "zod";
import type { DataChoice, TaskLimitsView, TaskType } from "@/lib/types";

// Bounds of plan.Merge (backend/internal/preview/plan/plan.go).
const MIN_MEMORY_MIB = 256;
const MIN_DISK_MIB = 1024;
export const MAX_ENV = 50;
const MAX_ENV_VALUE = 4096; // bytes
const MAX_ENV_BYTES = 32 << 10; // all values together, as JSON (plan.MaxEnvBytes)
const ENV_NAME = /^[A-Za-z_][A-Za-z0-9_]{0,99}$/;

export type Instance = TaskLimitsView["instance"];

/** The settings part of the form. Memory and disk are text so "" means the instance default. */
export interface SettingsValues {
  type: TaskType;
  data: { postgres: DataChoice; redis: Exclude<DataChoice, "shared">; minio: DataChoice };
  memory_mib: string;
  disk_mib: string;
  env: { name: string; value: string }[];
}

export const EMPTY_SETTINGS: SettingsValues = {
  type: "full",
  data: { postgres: "auto", redis: "auto", minio: "auto" },
  memory_mib: "",
  disk_mib: "",
  env: [],
};

/** The "settings" object of POST /api/tasks and /api/tasks/resolve: only what the user set (plan.Partial). */
export interface SettingsInput {
  type?: TaskType;
  data?: { postgres?: DataChoice; redis?: Exclude<DataChoice, "shared">; minio?: DataChoice };
  env?: Record<string, string>;
  memory_mib?: number;
  disk_mib?: number;
}

const bytes = (s: string) => new TextEncoder().encode(s).length;
const envTooBig = (env: Record<string, string>) => bytes(JSON.stringify(env)) > MAX_ENV_BYTES;
const envTooBigMessage = `Keep all values together under ${MAX_ENV_BYTES / 1024} KiB.`;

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

/** Checks the settings as plan.Merge does, so most mistakes show before a request. */
export function settingsSchema(instance?: Instance) {
  const choice = z.enum(["auto", "shared", "container"]);
  return z.object({
    type: z.enum(["full", "ui"]),
    data: z.object({ postgres: choice, redis: z.enum(["auto", "container"]), minio: choice }),
    memory_mib: mib(MIN_MEMORY_MIB, instance?.max_memory_mib, "memory"),
    disk_mib: mib(MIN_DISK_MIB, instance?.max_disk_mib, "disk"),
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
  });
}

/** The request body for settings the user changed; undefined when everything is the default. */
export function settingsBody(v: SettingsValues): SettingsInput | undefined {
  const out: SettingsInput = {};
  if (v.type !== "full") out.type = v.type;
  // A UI-only task uses the shared backend's data; the API refuses data choices for it.
  if (v.type === "full") {
    const data: NonNullable<SettingsInput["data"]> = {};
    if (v.data.postgres !== "auto") data.postgres = v.data.postgres;
    if (v.data.redis !== "auto") data.redis = v.data.redis;
    if (v.data.minio !== "auto") data.minio = v.data.minio;
    if (Object.keys(data).length) out.data = data;
  }
  if (v.memory_mib.trim()) out.memory_mib = Number(v.memory_mib.trim());
  if (v.disk_mib.trim()) out.disk_mib = Number(v.disk_mib.trim());
  const env = envRecord(v.env);
  if (Object.keys(env).length) out.env = env;
  return Object.keys(out).length ? out : undefined;
}

/** Form paths that take an API field error (§5.1, plan.FieldError.Field); the API's paths are the form's. */
const FORM_PATHS = [
  "project",
  "repo",
  "ref",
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
] as const;
type FormPath = (typeof FORM_PATHS)[number];

/** "must be at least 256" → "Must be at least 256." */
function sentence(s: string): string {
  const t = s.trim();
  const head = t.charAt(0).toUpperCase() + t.slice(1);
  return !head || /[.!?]$/.test(head) ? head : `${head}.`;
}

/**
 * Splits a 422's fields into errors for form inputs (in form order) and messages with no input, which the
 * form shows as its own error. Unknown paths are never dropped.
 */
export function mapFieldErrors(fields: Record<string, string> | undefined): { inputs: [FormPath, string][]; other: string[] } {
  const inputs: [FormPath, string][] = [];
  const other: string[] = [];
  for (const path of FORM_PATHS) if (fields?.[path]) inputs.push([path, sentence(fields[path])]);
  for (const [path, message] of Object.entries(fields ?? {})) {
    if (!(FORM_PATHS as readonly string[]).includes(path) && message) other.push(sentence(message));
  }
  return { inputs, other };
}

/** True when any mapped error belongs to the Settings section, so it opens. */
export const isSettingsPath = (p: FormPath) => p === "settings" || p.startsWith("settings.");

// Request-body check at the server-action boundary: the shape plan.ParseLayer accepts, nothing more.
const choice = z.enum(["auto", "shared", "container"]);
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
  })
  .strict();
