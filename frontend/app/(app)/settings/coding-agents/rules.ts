// Coding-agent input rules, mirrored from the API (openspec/changes/m2/contracts.md §4) so forms
// catch mistakes before a round trip. The API checks them again.
import { z } from "zod";
import type { AgentKey, AgentKeyLimits, AgentProvider } from "@/lib/types";
import { SLUG_PATTERN } from "@/lib/validation";

/** backend/internal/coding ValidModel. */
export const MODEL_PATTERN = /^[A-Za-z0-9._[\]-]{1,100}$/;
/** coding.MaxPrompt: bytes of one message. */
export const MAX_PROMPT_BYTES = 32 << 10;
/** Printable ASCII without spaces, 20..300 bytes, starting with the provider's prefix (sk-ant- for Claude, sk- but not sk-ant- for Codex). */
export const KEY_RULES: Record<AgentProvider, { pattern: RegExp; prefix: string; message: string }> = {
  claude: { pattern: /^sk-ant-[\x21-\x7e]{13,293}$/, prefix: "sk-ant-", message: "Paste the whole key. Anthropic keys start with sk-ant- and have no spaces." },
  codex: {
    pattern: /^sk-(?!ant-)[\x21-\x7e]{17,297}$/,
    prefix: "sk-",
    message: "Paste the whole key. An OpenAI API key starts with sk- and has no spaces. An sk-ant- key is Anthropic's: choose Claude Code.",
  },
};
export const MAX_TOKENS = 1e12;
export const MAX_RPM = 10000;
const MAX_MODELS = 20;
export const MAX_KEY_PROJECTS = 100;

export const keyNameSchema = z.string().trim().min(1, "Name the key.").max(100, "Keep it under 100 characters.");
export const keyValueSchema = (provider: AgentProvider) => z.string().trim().regex(KEY_RULES[provider].pattern, KEY_RULES[provider].message);
const tokens = z.number().int("Use a whole number.").min(0, "Use 0 or more.").max(MAX_TOKENS, "Use at most 1,000,000,000,000.");
export const limitsSchema = z.object({
  task_tokens: tokens,
  day_tokens: tokens,
  requests_per_minute: z.number().int("Use a whole number.").min(0, "Use 0 or more.").max(MAX_RPM, `Use at most ${MAX_RPM}.`),
  models: z
    .array(z.string().regex(MODEL_PATTERN, "A model name has letters, digits and . _ - [ ] only."))
    .max(MAX_MODELS, `At most ${MAX_MODELS} models.`)
    .refine((m) => new Set(m).size === m.length, "Each model only once."),
});
/** null = every project. */
const keyProjectsSchema = z
  .array(z.string().regex(SLUG_PATTERN))
  .min(1, "Pick at least one project, or allow all.")
  .max(MAX_KEY_PROJECTS, `At most ${MAX_KEY_PROJECTS} projects.`)
  .nullable();

/** The editable part of a key (Edit dialog, PATCH body). */
export const keySettingsSchema = z.object({ name: keyNameSchema, limits: limitsSchema, projects: keyProjectsSchema });
export type KeySettings = z.infer<typeof keySettingsSchema>;
export const newKeySchema = keySettingsSchema
  .extend({ scope: z.enum(["workspace", "personal"]), provider: z.enum(["claude", "codex"]), value: z.string().trim() })
  .superRefine((k, ctx) => {
    if (!KEY_RULES[k.provider].pattern.test(k.value)) ctx.addIssue({ code: "custom", path: ["value"], message: KEY_RULES[k.provider].message });
  });
export type NewKey = z.infer<typeof newKeySchema>;

/** zod issues as the API's field map: the first message per top-level field. */
export function fieldErrors(error: z.ZodError): Record<string, string> {
  const out: Record<string, string> = {};
  for (const issue of error.issues) {
    const key = issue.path.filter((p) => typeof p === "string").slice(0, 2).join(".") || "form";
    out[key] ??= issue.message;
  }
  return out;
}

export function promptBytes(s: string): number {
  return new TextEncoder().encode(s).length;
}

/** The prompt's problem, or "" when it can be sent. */
export function promptError(s: string): string {
  if (!s.trim()) return "Write what the agent should do.";
  if (promptBytes(s) > MAX_PROMPT_BYTES) return "Keep it under 32 KB.";
  return "";
}

const count = new Intl.NumberFormat("en", { notation: "compact", maximumFractionDigits: 1 });

/** 1.2M, 950K: token counts in tight places. */
export function compactNumber(n: number): string {
  return count.format(n);
}

/** "200K tokens per task · 2M per day · 50 requests/min · 2 models", or "No limits". */
export function limitsSummary(l: AgentKeyLimits): string {
  const parts: string[] = [];
  if (l.task_tokens) parts.push(`${compactNumber(l.task_tokens)} tokens per task`);
  if (l.day_tokens) parts.push(`${compactNumber(l.day_tokens)} tokens per day`);
  if (l.requests_per_minute) parts.push(`${l.requests_per_minute} requests per minute`);
  if (l.models.length) parts.push(l.models.length === 1 ? `only ${l.models[0]}` : `${l.models.length} models`);
  return parts.length ? parts.join(", ") : "No limits";
}

/**
 * Keys the API would accept for a task in project slug (contracts §4.1 "usable"; visible keys are already the
 * caller's or the workspace's); with provider, only that agent's.
 */
export function usableKeys(keys: AgentKey[], slug: string | undefined, provider?: AgentProvider): AgentKey[] {
  return keys.filter(
    (k) => !k.paused && (!provider || k.provider === provider) && (k.projects === null || (slug !== undefined && k.projects.some((p) => p.slug === slug))),
  );
}
