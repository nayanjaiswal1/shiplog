/** The browser-facing origin of this app: the same SHIPLOG_PUBLIC_URL the API reads. */
export const APP_URL = (process.env.SHIPLOG_PUBLIC_URL ?? "http://localhost:3000").replace(/\/+$/, "");

/**
 * Where to land after GitHub sign-in (for example the MCP consent screen).
 * GitHub's round trip drops `?next=`, so /auth/github keeps it in this
 * cookie and /auth/callback consumes it.
 */
export const LOGIN_NEXT_COOKIE = "login_next";
export const LOGIN_NEXT_PATH = "/auth/callback";
