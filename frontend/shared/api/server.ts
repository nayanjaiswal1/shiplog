import "server-only";
import { cookies } from "next/headers";
import { notFound, redirect } from "next/navigation";
import { cache } from "react";
import { forwardSetCookies } from "@/shared/api/set-cookie";

// Server-side client for a Go API that answers {data} / {error, fields} and
// authenticates with access_token + csrf_token cookies. Copied from MindForge.

export interface ActionResult<T = undefined> {
  ok?: boolean;
  data?: T;
  error?: string;
  fieldErrors?: Record<string, string>;
  status?: number;
}

/**
 * The backend could not be reached or answered 502/503/504. The session is
 * fine, so callers show a retryable error, never treat it as "logged out".
 */
class BackendUnavailableError extends Error {
  constructor(detail: string) {
    super(`Backend unavailable: ${detail}`);
    this.name = "BackendUnavailableError";
  }
}

const UNAVAILABLE = new Set([502, 503, 504]);

function baseURL(): string {
  const url = process.env.BACKEND_URL;
  if (!url) throw new Error("BACKEND_URL is not configured");
  return url;
}

async function authHeaders(): Promise<Record<string, string>> {
  const store = await cookies();
  const access = store.get("access_token")?.value ?? "";
  const csrf = store.get("csrf_token")?.value ?? "";
  return {
    "Content-Type": "application/json",
    Cookie: `access_token=${access}; csrf_token=${csrf}`,
    "X-CSRF-Token": csrf,
  };
}

/** The API's validation errors say "validation failed"; show the first field message instead. */
function actionErrorMessage(json: { error?: string; fields?: Record<string, string> }, fallback: string): string {
  if (json.error && json.error !== "validation failed") return json.error;
  const first = json.fields ? Object.values(json.fields)[0] : undefined;
  return first ?? json.error ?? fallback;
}

async function get<T>(path: string): Promise<T> {
  // authHeaders() reads cookies() first, which marks the render dynamic before baseURL() can throw at build time.
  const headers = await authHeaders();
  const res = await fetch(`${baseURL()}${path}`, { headers, cache: "no-store" }).catch((err: unknown) => {
    throw new BackendUnavailableError(`GET ${path}: ${err instanceof Error ? err.message : "network error"}`);
  });
  if (UNAVAILABLE.has(res.status)) throw new BackendUnavailableError(`GET ${path}: ${res.status}`);
  if (res.status === 401) redirect("/login");
  if (res.status === 404) notFound();
  const body = (await res.json().catch(() => ({}))) as { data?: T; error?: string };
  if (!res.ok) throw new Error(body.error ?? `GET ${path} failed: ${res.status}`);
  return body.data as T;
}

/** Server-component read: throws on error (error.tsx shows it), 401 → /login, 404 → not-found. Deduped per request. */
export const apiGet = cache(get) as <T>(path: string) => Promise<T>;

/** Like apiGet, but returns the error instead of throwing (for reads whose failure is expected, e.g. 422). */
export async function apiTry<T>(path: string): Promise<ActionResult<T>> {
  return apiAction<T>("GET", path);
}

/** Server-action call: never throws; returns {ok,data} or {error,fieldErrors,status}. */
export async function apiAction<T = undefined>(
  method: "GET" | "POST" | "DELETE",
  path: string,
  payload?: unknown,
): Promise<ActionResult<T>> {
  let res: Response;
  try {
    res = await fetch(`${baseURL()}${path}`, {
      method,
      headers: await authHeaders(),
      ...(payload === undefined ? {} : { body: JSON.stringify(payload) }),
      cache: "no-store",
    });
  } catch {
    return { error: "Could not reach the server. Try again." };
  }
  if (res.status === 401) redirect("/login");
  const json = (await res.json().catch(() => ({}))) as { data?: T; error?: string; fields?: Record<string, string> };
  if (!res.ok) {
    return { error: actionErrorMessage(json, `Request failed (${res.status}).`), fieldErrors: json.fields, status: res.status };
  }
  return { ok: true, data: json.data };
}

/**
 * POST for flows that mint or clear session cookies (login, OAuth exchange,
 * logout): forwards the backend's Set-Cookie onto the browser response.
 */
export async function authPost(path: string, payload?: unknown): Promise<ActionResult> {
  let res: Response;
  try {
    res = await fetch(`${baseURL()}${path}`, {
      method: "POST",
      headers: await authHeaders(),
      body: payload === undefined ? undefined : JSON.stringify(payload),
      cache: "no-store",
    });
  } catch {
    return { error: "Could not reach the server. Try again." };
  }
  await forwardSetCookies(res.headers);
  if (!res.ok) {
    const json = (await res.json().catch(() => ({}))) as { error?: string };
    return { error: json.error ?? `Request failed (${res.status}).`, status: res.status };
  }
  return { ok: true };
}
