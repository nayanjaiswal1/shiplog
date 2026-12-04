import { oauthCallback } from "@nayanjaiswal1/kit/auth/oauth-callback";

export const GET = oauthCallback({
  exchangePath: "/api/auth/exchange",
  appUrl: process.env.APP_URL ?? "http://localhost:3000",
  home: "/projects",
});
