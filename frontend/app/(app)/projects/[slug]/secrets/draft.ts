// "Draft it for me" (openspec/changes/m7/contracts.md §3.3, §8.4): input rules mirrored from the API and the
// sentence for each error it answers. The API checks everything again.
import type { AgentKey } from "@/lib/types";

/** The model the API uses for a Claude key without a model list (contracts m7 §3.3 step 1). */
const CLAUDE_DEFAULT_MODEL = "claude-opus-5-5";

/** What an empty model field means for this key, or null when the key needs one named (Codex without a list). */
export function defaultModel(key: Pick<AgentKey, "provider" | "limits">): string | null {
  if (key.limits.models.length) return key.limits.models[0] ?? null;
  return key.provider === "claude" ? CLAUDE_DEFAULT_MODEL : null;
}

/** Where a failed draft's message goes. */
export interface DraftError {
  field?: "repo" | "key_id" | "model";
  message: string;
  /** The parser's errors of draft_invalid, shown as code. */
  detail?: string;
}

const FIELDS = ["repo", "key_id", "model"] as const;

/** The API's answer that is not 200 as one message; the code is `code`, or `error` when the API puts it there. */
export function draftError(res: { status?: number; error?: string; code?: string; detail?: string; fieldErrors?: Record<string, string> }): DraftError {
  const code = res.code ?? res.error;
  switch (res.status) {
    case 404:
      return { message: "This project or repo is gone, or you no longer see it. Reload the page." };
    case 409:
      if (code === "key_limit") return { field: "key_id", message: "This key has used its tokens for today (UTC). Pick another key, or try again tomorrow." };
      return { field: "key_id", message: "This key is paused. Pick another key, or resume it in Settings → Coding agents." };
    case 422: {
      if (code === "draft_invalid") {
        return { message: "The model answered twice, but neither answer was a valid preview.yml. Try again, or pick another model.", detail: res.detail };
      }
      const field = FIELDS.find((f) => res.fieldErrors?.[f]);
      if (field) return { field, message: res.fieldErrors?.[field] ?? "Check this field." };
      return { message: res.error ?? "Check the fields." };
    }
    case 429:
      return { message: "You can draft 10 configs per hour. Try again later." };
    case 502:
      return { message: "The model provider did not answer properly. Try again in a minute." };
    case 504:
      return { message: "The model took longer than 100 seconds. Try again, or pick a faster model." };
    default:
      return { message: res.error ?? "Could not draft the config. Try again." };
  }
}
