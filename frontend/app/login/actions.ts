"use server";

import { redirect } from "next/navigation";
import { authPost } from "@nayanjaiswal1/kit/api/server";
import { safeNextPath } from "@nayanjaiswal1/kit/lib/utils";

export async function devLogin(next: string | null): Promise<{ error: string }> {
  const res = await authPost("/api/auth/dev-login");
  if (!res.ok) return { error: res.error ?? "Sign-in failed." };
  redirect(safeNextPath(next) ?? "/projects");
}
