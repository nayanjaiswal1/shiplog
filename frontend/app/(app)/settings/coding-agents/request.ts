import "server-only";
import { cookies } from "next/headers";
import { redirect } from "next/navigation";
import type { ActionResult } from "@nayanjaiswal1/kit/api/server";

// ponytail: kit apiAction only sends GET, POST and DELETE, so PATCH and PUT repeat its request and
// error handling here (projects/[slug]/secrets/actions.ts has a PUT copy). Replace both once kit takes them.
export async function apiWrite<T>(method: "PATCH" | "PUT", path: string, payload: unknown): Promise<ActionResult<T>> {
  const base = process.env.BACKEND_URL;
  if (!base) throw new Error("BACKEND_URL is not configured");
  const store = await cookies();
  const csrf = store.get("csrf_token")?.value ?? "";
  let res: Response;
  try {
    res = await fetch(`${base}${path}`, {
      method,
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
  const json = (await res.json().catch(() => ({}))) as { data?: T; error?: string; fields?: Record<string, string> };
  if (res.ok) return { ok: true, data: json.data };
  const field = json.fields ? Object.values(json.fields)[0] : undefined;
  const error = json.error && json.error !== "validation failed" ? json.error : (field ?? json.error ?? `Request failed (${res.status}).`);
  return { error, fieldErrors: json.fields, status: res.status };
}
