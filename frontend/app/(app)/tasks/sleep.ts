// Sleeping previews (openspec/changes/m6/contracts.md §3.4, §9): the words for an asleep task and when to ask
// whether to delete it. Shared by the task list, the task page and their tests.
import type { TaskState } from "@/lib/types";

/** runnerapi.WakingDetail: the asleep task's detail while its services start again. */
export const WAKING_DETAIL = "Waking up";

/** runnerapi.AskDeleteAfter: 14 days asleep. */
export const ASK_DELETE_AFTER_MS = 14 * 24 * 60 * 60 * 1000;

/** The API's openable: the preview has a link; opening a sleeping one wakes it. */
export function openable(state: TaskState): boolean {
  return state === "ready" || state === "asleep";
}

/** True while an asleep task is starting again. */
export function waking(state: TaskState, detail: string): boolean {
  return state === "asleep" && detail === WAKING_DETAIL;
}

/** "Waking up" for an asleep task that is starting again, "Asleep" otherwise; undefined for other states. */
export function asleepLabel(state: TaskState, detail: string): string | undefined {
  if (state !== "asleep") return undefined;
  return waking(state, detail) ? WAKING_DETAIL : "Asleep";
}

/**
 * The list row's 14-day marker (the Summary has no ask_delete): asleep for at least 14 days at now. A missing or
 * unreadable asleep_since never asks.
 */
export function sleptTooLong(t: { state: TaskState; asleep_since: string | null }, now: number): boolean {
  if (t.state !== "asleep" || !t.asleep_since) return false;
  const since = Date.parse(t.asleep_since);
  return Number.isFinite(since) && now - since >= ASK_DELETE_AFTER_MS;
}

/** The banner and row marker sentence. */
export const ASK_DELETE_TEXT = "This preview has slept for 14 days. Delete it, or keep it.";
