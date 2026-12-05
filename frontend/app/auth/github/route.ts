import { NextResponse, type NextRequest } from "next/server";
import { safeNextPath } from "@nayanjaiswal1/kit/lib/utils";
import { APP_URL, LOGIN_NEXT_COOKIE, LOGIN_NEXT_PATH } from "@/lib/app-url";

/** Starts GitHub sign-in, remembering a same-origin `next` path for the callback. */
export function GET(req: NextRequest) {
  const res = NextResponse.redirect(new URL("/api/auth/github", APP_URL));
  const next = safeNextPath(req.nextUrl.searchParams.get("next"));
  if (next) {
    res.cookies.set(LOGIN_NEXT_COOKIE, next, {
      httpOnly: true,
      sameSite: "lax",
      secure: APP_URL.startsWith("https://"),
      path: LOGIN_NEXT_PATH,
      maxAge: 600,
    });
  }
  return res;
}
