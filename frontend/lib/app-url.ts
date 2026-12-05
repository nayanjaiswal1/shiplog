/** The browser-facing origin of this app. */
export const APP_URL = process.env.APP_URL ?? "http://localhost:3000";

/**
 * Where to land after GitHub sign-in (for example the MCP consent screen).
 * GitHub's round trip drops `?next=`, so /auth/github keeps it in this
 * cookie and /auth/callback consumes it.
 */
export const LOGIN_NEXT_COOKIE = "login_next";
export const LOGIN_NEXT_PATH = "/auth/callback";
