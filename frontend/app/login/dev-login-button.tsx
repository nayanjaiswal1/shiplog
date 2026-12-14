"use client";

import { Terminal } from "lucide-react";
import { useTransition } from "react";
import { toast } from "sonner";
import { Button } from "@/shared/ui/button";
import { devLogin } from "./actions";

/** `primary` when it is the only way to sign in. */
export function DevLoginButton({ next, primary }: { next: string | null; primary: boolean }) {
  const [pending, start] = useTransition();
  return (
    <Button
      variant={primary ? "default" : "outline"}
      size="lg"
      disabled={pending}
      onClick={() =>
        start(async () => {
          const res = await devLogin(next);
          if (res?.error) toast.error(res.error);
        })
      }
    >
      <Terminal aria-hidden />
      {pending ? "Signing in…" : "Sign in with local gh CLI"}
    </Button>
  );
}
