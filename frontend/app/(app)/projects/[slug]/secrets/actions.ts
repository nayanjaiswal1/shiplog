"use server";

import { revalidatePath } from "next/cache";
import { cookies } from "next/headers";
import { redirect } from "next/navigation";
import { apiAction, type ActionResult } from "@nayanjaiswal1/kit/api/server";
import { SLUG_PATTERN } from "@/lib/validation";
import { SECRET_NAME, secretValueError } from "./names";

function secretPath(slug: string, name: string): string | null {
  if (!SLUG_PATTERN.test(slug) || !SECRET_NAME.test(name)) return null;
  return `/api/projects/${slug}/secrets/${name}`;
}

// ponytail: kit apiAction has no PUT, so this repeats its request and error handling for one call. Switch to apiAction once kit takes PUT.
async function apiPut(path: string, payload: unknown): Promise<ActionResult> {
  const base = process.env.BACKEND_URL;
  if (!base) throw new Error("BACKEND_URL is not configured");
  const store = await cookies();
  const csrf = store.get("csrf_token")?.value ?? "";
  let res: Response;
  try {
    res = await fetch(`${base}${path}`, {
      method: "PUT",
      headers: {
        "Content-Type": "application/json",
        Cookie: `access_token=${store.get("access_token")?.value ?? ""}; csrf_token=${csrf}`,
        "X-CSRF-Token": csrf,
      },
      body: JSON.stringify(payload),
      cache: "no-store",
    });
  } catch {
    return { error: "Could not reach the server. Try again." };
  }
  if (res.status === 401) redirect("/login");
  if (res.ok) return { ok: true };
  const json = (await res.json().catch(() => ({}))) as { error?: string; fields?: Record<string, string> };
  const field = json.fields ? Object.values(json.fields)[0] : undefined;
  const error = json.error && json.error !== "validation failed" ? json.error : (field ?? json.error ?? `Request failed (${res.status}).`);
  return { error, fieldErrors: json.fields, status: res.status };
}

/** Adds or replaces a secret's value. */
export async function saveSecret(slug: string, name: string, value: string): Promise<ActionResult> {
  const path = secretPath(slug, name);
  if (!path) return { error: "Use capital letters, digits and _, starting with a letter.", fieldErrors: { name: "Use capital letters, digits and _, starting with a letter." } };
  const bad = secretValueError(value);
  if (bad) return { error: bad, fieldErrors: { value: bad } };
  const res = await apiPut(path, { value });
  if (res.ok) revalidatePath(`/projects/${slug}/secrets`);
  return res;
}

export async function deleteSecret(slug: string, name: string): Promise<ActionResult> {
  const path = secretPath(slug, name);
  if (!path) return { error: "Secret not found." };
  const res = await apiAction("DELETE", path);
  if (res.ok) revalidatePath(`/projects/${slug}/secrets`);
  return res;
}
