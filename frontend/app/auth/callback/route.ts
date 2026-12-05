import { cookies } from "next/headers";
import { NextResponse, type NextRequest } from "next/server";
import { oauthCallback } from "@nayanjaiswal1/kit/auth/oauth-callback";
import { safeNextPath } from "@nayanjaiswal1/kit/lib/utils";
import { APP_URL, LOGIN_NEXT_COOKIE, LOGIN_NEXT_PATH } from "@/lib/app-url";

const HOME = "/projects";
const signIn = oauthCallback({ exchangePath: "/api/auth/exchange", appUrl: APP_URL, home: HOME });

export async function GET(req: NextRequest) {
  const res = await signIn(req);
  const store = await cookies();
  const next = safeNextPath(store.get(LOGIN_NEXT_COOKIE)?.value);
  store.delete({ name: LOGIN_NEXT_COOKIE, path: LOGIN_NEXT_PATH });
  // Only a successful sign-in lands on HOME; errors keep their /login redirect.
  if (!next || res.headers.get("location") !== new URL(HOME, APP_URL).toString()) return res;
  return NextResponse.redirect(new URL(next, APP_URL));
}
