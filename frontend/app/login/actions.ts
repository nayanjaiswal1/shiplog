"use server";

import { redirect } from "next/navigation";
import { authPost } from "@/shared/api/server";
import { safeNextPath } from "@/shared/lib/utils";

export async function devLogin(next: string | null): Promise<{ error: string }> {
  const res = await authPost("/api/auth/dev-login");
  if (!res.ok) return { error: res.error ?? "Sign-in failed." };
  redirect(safeNextPath(next) ?? "/projects");
}
