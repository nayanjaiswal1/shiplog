// Setup page logic (openspec/changes/m7/contracts.md §3.2, §8.1), kept out of the components so it is tested.
import type { SetupApp } from "@/lib/types";

/** A GitHub login, as the API checks the org field (§3.2). */
export const ORG_PATTERN = /^[A-Za-z0-9][A-Za-z0-9-]{0,38}$/;

/** How long the done view waits for the API to come back in ready mode, and how often it asks. */
export const DONE_POLL_MS = 2_000;
export const DONE_WAIT_MS = 120_000;

/** The setup token from the URL fragment install.sh prints ("#token=…"); "" when there is none. */
export function tokenFromHash(hash: string): string {
  return new URLSearchParams(hash.replace(/^#/, "")).get("token")?.trim() ?? "";
}

/** One sentence per ?error= code of the App callback (§3.2 step 4). */
const CALLBACK_ERRORS: Record<string, string> = {
  state: "GitHub came back to a different browser session than the one that started, or it took over an hour. Create the App again from this page.",
  conversion: "GitHub made the App, but shiplog could not fetch its keys from GitHub. Delete the half-made App in your GitHub settings, then create it again.",
  exists: "This install already has a GitHub App. To use another one, follow \u201cStart over with another GitHub App\u201d in docs/install.md.",
  closed: "Setup is closed: GitHub is already configured for this install.",
};

export function callbackErrorMessage(code: string): string {
  return CALLBACK_ERRORS[code] ?? "Creating the GitHub App did not finish. Try again.";
}

/** Where an answer of POST /api/setup/github/manifest that is not 200 sends its message. */
export interface ManifestError {
  field?: "token" | "org";
  message: string;
}

export function manifestError(status: number, body: { error?: string; code?: string; fields?: Record<string, string> }): ManifestError {
  const code = body.code ?? body.error;
  if (status === 403 || code === "bad_token") return { field: "token", message: "This setup token is wrong. Copy it again from the line install.sh printed, or from SHIPLOG_SETUP_TOKEN in deploy/local/.env." };
  if (status === 409 || code === "setup_closed") return { message: "Setup is already done. Reload this page to sign in." };
  if (status === 422 && body.fields?.org) return { field: "org", message: body.fields.org };
  if (status === 429) return { message: "Too many tries. Wait a minute, then try again." };
  if (status >= 500) return { message: "The shiplog server could not answer. Check that it is running, then try again." };
  return { message: body.fields ? (Object.values(body.fields)[0] ?? "Check the fields.") : (body.error ?? `Request failed (${status}).`) };
}

/** GitHub's settings page of the App, where "Expire user authorization tokens" is turned off. */
export function appSettingsURL(app: SetupApp): string {
  let origin: string;
  try {
    origin = new URL(app.html_url).origin;
  } catch {
    origin = "https://github.com";
  }
  const slug = encodeURIComponent(app.slug);
  return app.owner_type === "Organization" ? `${origin}/organizations/${encodeURIComponent(app.owner_login)}/settings/apps/${slug}` : `${origin}/settings/apps/${slug}`;
}
