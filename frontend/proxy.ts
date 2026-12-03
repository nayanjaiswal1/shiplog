import { authProxy } from "@nayanjaiswal1/kit/auth/proxy";

// Every page needs a session except these. The API and MCP do their own auth.
export const proxy = authProxy({ publicPrefixes: ["/login", "/auth/callback", "/api/", "/mcp"] });

export const config = {
  matcher: ["/((?!_next/static|_next/image|favicon.ico|icon.svg).*)"],
};
