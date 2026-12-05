import { authProxy } from "@nayanjaiswal1/kit/auth/proxy";

// Every page needs a session except these. The API, MCP and the OAuth
// endpoints for MCP clients do their own auth; /oauth/authorize (consent) does not.
export const proxy = authProxy({
  publicPrefixes: ["/login", "/auth/callback", "/auth/github", "/api/", "/mcp", "/.well-known/", "/oauth/token", "/oauth/register", "/oauth/revoke"],
});

export const config = {
  matcher: ["/((?!_next/static|_next/image|favicon.ico|icon.svg).*)"],
};
