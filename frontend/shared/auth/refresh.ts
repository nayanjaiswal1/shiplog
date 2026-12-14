import { NextResponse, type NextRequest } from "next/server";

// Silent session refresh for a Next.js proxy in front of a Go API that issues
// access_token / refresh_token / csrf_token cookies. Copied from MindForge's proxy.ts.

/** True when the JWT is missing, unparseable or expires within 15 s. Signature is not checked (the API does). */
export function jwtExpired(token: string | undefined): boolean {
  if (!token) return true;
  try {
    const parts = token.split(".");
    if (parts.length !== 3) return true;
    const pad = parts[1].length % 4;
    const b64 = parts[1].replace(/-/g, "+").replace(/_/g, "/") + "=".repeat(pad ? 4 - pad : 0);
    const payload = JSON.parse(atob(b64)) as { exp?: number };
    if (!payload.exp) return true;
    return Date.now() / 1000 >= payload.exp - 15;
  } catch {
    return true;
  }
}

/** /login?next=<original path>, so sign-in returns the user where they were. */
function loginRedirect(request: NextRequest, loginPath = "/login"): NextResponse {
  const url = request.nextUrl.clone();
  url.pathname = loginPath;
  url.search = "";
  url.searchParams.set("next", request.nextUrl.pathname + request.nextUrl.search);
  return NextResponse.redirect(url);
}

function appendSetCookies(response: NextResponse, setCookies: string[]): NextResponse {
  for (const c of setCookies) response.headers.append("Set-Cookie", c);
  return response;
}

/**
 * Lets the request through when the access token is live; otherwise rotates the
 * session via POST {backendUrl}/api/auth/refresh and forwards the new cookies to
 * both this render and the browser. No refresh token → /login. Backend down → 503
 * (the session may be fine, so never a logout).
 */
export async function refreshSession(request: NextRequest, backendUrl: string): Promise<NextResponse> {
  const access = request.cookies.get("access_token")?.value;
  const refresh = request.cookies.get("refresh_token")?.value;
  const csrf = request.cookies.get("csrf_token")?.value ?? "";
  if (!jwtExpired(access)) return NextResponse.next({ request });
  if (!refresh) return loginRedirect(request);

  let res: Response;
  try {
    res = await fetch(`${backendUrl}/api/auth/refresh`, {
      method: "POST",
      headers: { Cookie: `refresh_token=${refresh}; csrf_token=${csrf}`, "X-CSRF-Token": csrf },
      cache: "no-store",
      signal: AbortSignal.timeout(5000),
    });
  } catch {
    return new NextResponse("Service temporarily unavailable. Retry in a moment.", {
      status: 503,
      headers: { "Retry-After": "2", "Cache-Control": "no-store" },
    });
  }
  const setCookies = res.headers.getSetCookie();
  if (!res.ok) return appendSetCookies(loginRedirect(request), setCookies);
  // Rewrite this request's Cookie header so server components in the same render see the fresh token.
  for (const raw of setCookies) {
    const pair = raw.split(";", 1)[0];
    const eq = pair.indexOf("=");
    if (eq > 0) request.cookies.set(pair.slice(0, eq), pair.slice(eq + 1));
  }
  return appendSetCookies(NextResponse.next({ request }), setCookies);
}
