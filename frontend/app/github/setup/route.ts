import { type NextRequest, NextResponse } from "next/server";
import { apiAction } from "@nayanjaiswal1/kit/api/server";
import { APP_URL } from "@/lib/app-url";

// The GitHub App's Setup URL. GitHub sends the installer here after an install
// (installation_id, setup_action, and the state we passed: the workspace to
// link). The API checks the installer administers the account before linking.
// proxy.ts has refreshed the session by the time this runs.
export async function GET(req: NextRequest): Promise<NextResponse> {
  const q = req.nextUrl.searchParams;
  const back = (outcome: string) => NextResponse.redirect(new URL(`/workspace?github=${outcome}`, APP_URL));
  if (q.get("setup_action") === "request") return back("requested");
  const installationId = Number(q.get("installation_id"));
  if (!Number.isSafeInteger(installationId) || installationId <= 0) return back("404");
  const res = await apiAction("POST", "/api/workspaces/link-installation", { installation_id: installationId, state: q.get("state") ?? "" });
  if (res.ok) return back("linked");
  return back(res.status && [403, 404, 409, 503].includes(res.status) ? String(res.status) : "error");
}
