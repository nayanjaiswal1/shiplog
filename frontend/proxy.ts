import { NextResponse, type NextRequest } from "next/server";
import { refreshSession } from "@/shared/auth/refresh";

// Every page needs a session except these. The API and MCP do their own auth.
const PUBLIC_PREFIXES = ["/login", "/auth/callback", "/api/", "/mcp"];

export async function proxy(request: NextRequest): Promise<NextResponse> {
  const { pathname } = request.nextUrl;
  if (PUBLIC_PREFIXES.some((p) => pathname === p || pathname.startsWith(p))) return NextResponse.next();
  const backendUrl = process.env.BACKEND_URL;
  if (!backendUrl) return new NextResponse("BACKEND_URL is not configured", { status: 500 });
  return refreshSession(request, backendUrl);
}

export const config = {
  matcher: ["/((?!_next/static|_next/image|favicon.ico|icon.svg).*)"],
};
