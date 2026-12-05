"use server";

import { redirect } from "next/navigation";
import { apiAction, type ActionResult } from "@nayanjaiswal1/kit/api/server";
import type { OAuthRequest } from "@/lib/types";

/** Approves the request for one workspace and sends the browser back to the app with a code. */
export async function approveConnection(request: OAuthRequest, workspaceId: string): Promise<ActionResult> {
  const res = await apiAction<{ redirect_url: string }>("POST", "/api/oauth/authorize", { ...request, workspace_id: workspaceId });
  if (!res.ok || !res.data?.redirect_url) return { error: res.error ?? "Could not connect the app." };
  redirect(res.data.redirect_url);
}
