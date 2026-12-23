// The task limits form: text inputs where "" means no limit, and the PUT /api/task-limits body (contracts m3 §5.4).
import { z } from "zod";
import type { TaskLimits } from "@/lib/types";

// The task_limits table's checks (013_tasks_m3.sql).
const MAX_COUNT = 1000;
const MAX_MEMORY_MIB = 16777216;

const limit = (max: number, unit: string) =>
  z
    .string()
    .trim()
    .regex(/^\d*$/, `Use a whole number${unit}, or leave it empty for no limit.`)
    .refine((s) => !s || Number(s) <= max, `Use at most ${max.toLocaleString("en")}.`);

export const limitsSchema = z.object({
  max_running: limit(MAX_COUNT, ""),
  max_memory_mib: limit(MAX_MEMORY_MIB, " of MiB"),
  max_queued: limit(MAX_COUNT, ""),
});
export type LimitsValues = z.infer<typeof limitsSchema>;

/** API limits as form text. */
export function limitsValues(l: TaskLimits | undefined): LimitsValues {
  const s = (n: number | null | undefined) => (n === null || n === undefined ? "" : String(n));
  return { max_running: s(l?.max_running), max_memory_mib: s(l?.max_memory_mib), max_queued: s(l?.max_queued) };
}

/** Form text as API limits: "" is null (no limit at that level). */
export function limitsBody(v: LimitsValues): TaskLimits {
  const n = (s: string) => (s.trim() ? Number(s.trim()) : null);
  return { max_running: n(v.max_running), max_memory_mib: n(v.max_memory_mib), max_queued: n(v.max_queued) };
}
