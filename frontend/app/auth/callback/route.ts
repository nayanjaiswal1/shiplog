import { oauthCallback } from "@/shared/auth/oauth-callback";

export const GET = oauthCallback({
  exchangePath: "/api/auth/exchange",
  appUrl: process.env.APP_URL ?? "http://localhost:3000",
  home: "/projects",
});
