"use server";

import { revalidatePath } from "next/cache";
import { apiAction, type ActionResult } from "@nayanjaiswal1/kit/api/server";
import { apiWrite } from "../coding-agents/request";
import { UUID } from "../../tasks/ids";
import { limitsBody, limitsSchema, type LimitsValues } from "./limits";

function refresh() {
  revalidatePath("/settings/limits");
  revalidatePath("/tasks");
}

/** Saves the workspace's limits (userId "") or one person's. */
export async function saveLimits(userId: string, values: LimitsValues): Promise<ActionResult> {
  if (userId !== "" && !UUID.test(userId)) return { error: "Pick a member.", fieldErrors: { user_id: "Pick a member." }, status: 422 };
  const parsed = limitsSchema.safeParse(values);
  if (!parsed.success) {
    const fieldErrors = Object.fromEntries(parsed.error.issues.map((i) => [String(i.path[0]), i.message]));
    return { error: parsed.error.issues[0]?.message ?? "Check the limits.", fieldErrors, status: 422 };
  }
  const res = await apiWrite<undefined>("PUT", "/api/task-limits", { user_id: userId, ...limitsBody(parsed.data) });
  if (res.ok) refresh();
  return res;
}

/** Removes a person's row; the workspace's limits apply to them again. */
export async function removePersonLimits(userId: string): Promise<ActionResult> {
  if (!UUID.test(userId)) return { error: "Member not found." };
  const res = await apiAction("DELETE", `/api/task-limits/people/${userId}`);
  if (res.ok) refresh();
  return res;
}

/** Lets install runners take this workspace's tasks, or stops it; claimed tasks stay where they are. */
export async function setInstallRunners(enabled: boolean): Promise<ActionResult> {
  if (typeof enabled !== "boolean") return { error: "Choose on or off." };
  const res = await apiWrite<undefined>("PUT", "/api/task-limits/install-runners", { enabled });
  if (res.ok) {
    refresh();
    revalidatePath("/settings/runners");
  }
  return res;
}
