import { cookies } from "next/headers";
import { NextResponse, type NextRequest } from "next/server";
import { authPost } from "@/shared/api/server";

// Route handler for /auth/callback: trades the one-time token from the Go
// OAuth redirect (plus the oauth_nonce cookie it set) for session cookies.
// Copied from MindForge's app/auth/callback/route.ts.
export function oauthCallback({ exchangePath, appUrl, home = "/", login = "/login" }: {
  exchangePath: string;
  appUrl: string;
  home?: string;
  login?: string;
}) {
  return async function GET(req: NextRequest) {
    const token = req.nextUrl.searchParams.get("token");
    const loginUrl = new URL(login, appUrl);
    const nonce = req.cookies.get("oauth_nonce")?.value;
    // Single use: clear it whatever the outcome.
    (await cookies()).delete("oauth_nonce");
    if (!token || !nonce) {
      loginUrl.searchParams.set("error", "missing_token");
      return NextResponse.redirect(loginUrl);
    }
    const res = await authPost(exchangePath, { token, nonce });
    if (!res.ok) {
      loginUrl.searchParams.set("error", "exchange_failed");
      return NextResponse.redirect(loginUrl);
    }
    return NextResponse.redirect(new URL(home, appUrl));
  };
}
