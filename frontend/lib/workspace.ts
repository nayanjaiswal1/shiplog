import "server-only";
import { apiGet } from "@nayanjaiswal1/kit/api/server";
import type { Workspaces, WorkspaceSummary } from "@/lib/types";

/** The caller's workspaces and invites; deduplicated per request by apiGet. */
export function getWorkspaces(): Promise<Workspaces> {
  return apiGet<Workspaces>("/api/workspaces");
}

/** The workspace every page reads; the API falls back to the personal one. */
export async function activeWorkspace(): Promise<WorkspaceSummary> {
  const { items } = await getWorkspaces();
  const active = items.find((w) => w.active) ?? items[0];
  if (!active) throw new Error("no workspace");
  return active;
}

/** Owners and admins change projects, repos and members. */
export function canManage(ws: WorkspaceSummary): boolean {
  return ws.role === "owner" || ws.role === "admin";
}
