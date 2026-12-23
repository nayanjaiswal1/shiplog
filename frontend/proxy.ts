import { authProxy } from "@nayanjaiswal1/kit/auth/proxy";

// Every page needs a session except these (/setup is the first-run page, before anyone can sign in); /oauth/authorize (consent) does too.
export const proxy = authProxy({ publicPrefixes: ["/login", "/auth/callback", "/auth/github", "/setup"] });

// The API, MCP and the OAuth endpoints for MCP clients do their own auth and
// skip the proxy entirely: it would buffer request bodies (capped at 10 MB),
// and GitHub webhooks reach 25 MiB.
export const config = {
  matcher: ["/((?!_next/static|_next/image|favicon.ico|icon.svg|api/|mcp$|\\.well-known/|oauth/token$|oauth/register$|oauth/revoke$).*)"],
};
