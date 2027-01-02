// The Compare page's sums: changed files of both sides together, and the settings that differ (contracts m4 §4, §8).
import type { CompareSide, TaskSettings, TaskSources } from "@/lib/types";
import { AGENT_LABEL, DATA_LABEL, formatMiB, formatMinutes, TYPE_LABEL } from "../labels";
import { idleMinutes } from "../settings-form";

type FileRow = { path: string; a: number; b: number };

/** Paths of both sides, by path; a count of 0 means the file changed only on the other side. */
export function mergeFiles(a: CompareSide["files"], b: CompareSide["files"]): FileRow[] {
  const rows = new Map<string, FileRow>();
  for (const f of a) rows.set(f.path, { path: f.path, a: f.changes, b: 0 });
  for (const f of b) rows.set(f.path, { path: f.path, a: rows.get(f.path)?.a ?? 0, b: f.changes });
  return [...rows.values()].sort((x, y) => (x.path < y.path ? -1 : x.path > y.path ? 1 : 0));
}

type SettingDiff = { key: string; label: string; a: string; b: string; aSource: string; bSource: string };

/** Each final field as a label and a value, keyed by its sources key. */
function fields(s: TaskSettings): Map<string, [string, string]> {
  const out = new Map<string, [string, string]>([
    ["type", ["Type", TYPE_LABEL[s.type]]],
    ["data.postgres", ["Postgres", DATA_LABEL[s.data.postgres]]],
    ["data.redis", ["Redis", DATA_LABEL[s.data.redis]]],
    ["data.minio", ["MinIO", DATA_LABEL[s.data.minio]]],
    ["memory_mib", ["Memory", formatMiB(s.memory_mib)]],
    ["disk_mib", ["Disk", formatMiB(s.disk_mib)]],
    ["idle_minutes", ["Sleep after", formatMinutes(idleMinutes(s))]],
    ["agent", ["Agent", AGENT_LABEL[s.agent] ?? s.agent]],
    ["model", ["Model", s.model || "Agent's default"]],
    ["prompt_before", ["Before prompt", s.prompt_before || "None"]],
    ["prompt_after", ["After prompt", s.prompt_after || "None"]],
    ["labels", ["Labels", s.labels?.length ? s.labels.join(", ") : "Any runner"]],
  ]);
  for (const [name, value] of Object.entries(s.env ?? {})) out.set(`env.${name}`, [`Env ${name}`, value]);
  (s.rules ?? []).forEach((r, i) => out.set(`rules.${i}`, [`Rule ${i + 1}`, r]));
  return out;
}

/** The final settings that differ between two tasks, with each side's source key ("" when the side lacks it). */
export function settingsDiff(a: { settings: TaskSettings; sources: TaskSources }, b: { settings: TaskSettings; sources: TaskSources }): SettingDiff[] {
  const fa = fields(a.settings);
  const fb = fields(b.settings);
  const keys = [...new Set([...fa.keys(), ...fb.keys()])];
  const out: SettingDiff[] = [];
  for (const key of keys) {
    const x = fa.get(key);
    const y = fb.get(key);
    if (x && y && x[1] === y[1]) continue;
    out.push({
      key,
      label: (x ?? y)?.[0] ?? key,
      a: x ? x[1] : "Not set",
      b: y ? y[1] : "Not set",
      aSource: x ? (a.sources[key] ?? "built_in") : "",
      bSource: y ? (b.sources[key] ?? "built_in") : "",
    });
  }
  return out;
}

const seconds = new Intl.NumberFormat("en", { maximumFractionDigits: 0 });

/** 312 → "5 min 12 s". */
export function formatSeconds(s: number): string {
  if (s < 60) return `${seconds.format(s)} s`;
  const m = Math.floor(s / 60);
  if (m < 60) return `${m} min ${s % 60} s`;
  return `${Math.floor(m / 60)} h ${m % 60} min`;
}
