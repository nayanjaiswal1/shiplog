"use client";

import { useEffect, useRef, useState } from "react";
import { CircleAlert, Loader2 } from "lucide-react";
import { Button } from "@nayanjaiswal1/kit/ui/button";
import { Field } from "@nayanjaiswal1/kit/ui/field";
import { Input } from "@nayanjaiswal1/kit/ui/input";
import { PasswordInput } from "@nayanjaiswal1/kit/ui/password-input";
import { Segmented } from "@nayanjaiswal1/kit/ui/segmented";
import { GitHubMark } from "@/components/github-mark";
import type { ManifestResponse } from "@/lib/types";
import { ORG_PATTERN, manifestError, tokenFromHash } from "./setup";

type Owner = "user" | "org";
const OWNERS = [
  { value: "user", label: "Your account" },
  { value: "org", label: "An organization" },
] as const;

/**
 * Creates the GitHub App through GitHub's manifest flow (contracts m7 §3.2): the API answers the manifest and
 * sets the state cookie, then a hidden form POSTs the manifest to GitHub, which comes back to the API's callback.
 */
export function SetupForm() {
  const [owner, setOwner] = useState<Owner>("user");
  const [org, setOrg] = useState("");
  const [errors, setErrors] = useState<{ token?: string; org?: string; form?: string }>({});
  const [pending, setPending] = useState(false);
  const formRef = useRef<HTMLFormElement>(null);
  const manifestRef = useRef<HTMLInputElement>(null);
  const tokenRef = useRef<HTMLInputElement>(null);

  // The token comes in the fragment so it is never sent in a request or logged; drop it from the address bar.
  useEffect(() => {
    const fromHash = tokenFromHash(window.location.hash);
    if (!fromHash || !tokenRef.current) return;
    tokenRef.current.value = fromHash;
    window.history.replaceState(window.history.state, "", window.location.pathname + window.location.search);
  }, []);

  // Back from GitHub restores this page from the back/forward cache with the button still busy.
  useEffect(() => {
    const reset = (e: PageTransitionEvent) => {
      if (e.persisted) setPending(false);
    };
    window.addEventListener("pageshow", reset);
    return () => window.removeEventListener("pageshow", reset);
  }, []);

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    const t = tokenRef.current?.value.trim() ?? "";
    const o = owner === "org" ? org.trim() : "";
    const next: typeof errors = {};
    if (!t) next.token = "Paste the setup token install.sh printed.";
    if (owner === "org" && !ORG_PATTERN.test(o)) next.org = "Use the organization's GitHub login, such as acme-inc.";
    setErrors(next);
    if (next.token || next.org) {
      document.getElementById(next.token ? "setup-token" : "setup-org")?.focus();
      return;
    }
    setPending(true);
    let res: Response;
    try {
      res = await fetch("/api/setup/github/manifest", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ token: t, org: o }),
      });
    } catch {
      setPending(false);
      setErrors({ form: "Could not reach the shiplog server. Check that it is running, then try again." });
      return;
    }
    const body = (await res.json().catch(() => ({}))) as { data?: ManifestResponse; error?: string; code?: string; fields?: Record<string, string> };
    const target = res.ok ? safePostURL(body.data?.post_url) : null;
    if (!res.ok || !target || !body.data?.manifest) {
      setPending(false);
      const err = res.ok ? { message: "The server answered without a GitHub address. Try again." } : manifestError(res.status, body);
      setErrors(err.field ? { [err.field]: err.message } : { form: err.message });
      if (err.field) document.getElementById(err.field === "token" ? "setup-token" : "setup-org")?.focus();
      return;
    }
    // Stays pending: the browser leaves for GitHub.
    const form = formRef.current;
    const field = manifestRef.current;
    if (!form || !field) return;
    form.action = target;
    field.value = JSON.stringify(body.data.manifest);
    form.submit();
  }

  return (
    <>
      <form onSubmit={submit} noValidate className="flex flex-col gap-5" aria-busy={pending}>
        <Field id="setup-token" label="Setup token" hint="Filled in from the link install.sh printed. It is SHIPLOG_SETUP_TOKEN in deploy/local/.env." error={errors.token}>
          {(aria) => (
            <PasswordInput
              {...aria}
              name="token"
              autoComplete="off"
              spellCheck={false}
              autoCapitalize="none"
              ref={tokenRef}
              defaultValue=""
              placeholder="64 characters…"
            />
          )}
        </Field>

        <div className="flex flex-col gap-2">
          <span className="text-sm font-medium">
            Who owns the App
          </span>
          <Segmented<Owner> ariaLabel="Who owns the App" options={OWNERS} value={owner} showLabels itemWidth="8.5rem" onChange={setOwner} className="self-start" />
          <p className="text-sm text-muted-foreground">
            {owner === "user" ? "The App belongs to your GitHub account. You become an admin of this install's runner." : "The App belongs to an organization you administer."}
          </p>
        </div>

        {owner === "org" ? (
          <Field id="setup-org" label="Organization login" error={errors.org}>
            {(aria) => (
              <Input
                {...aria}
                name="org"
                autoComplete="off"
                spellCheck={false}
                autoCapitalize="none"
                maxLength={39}
                value={org}
                onChange={(e) => setOrg(e.target.value)}
                placeholder="acme-inc…"
              />
            )}
          </Field>
        ) : null}

        {errors.form ? (
          <p role="alert" className="alert-error">
            <CircleAlert aria-hidden className="mt-0.5 size-4 shrink-0" />
            {errors.form}
          </p>
        ) : null}

        <Button type="submit" size="lg" disabled={pending}>
          {pending ? <Loader2 aria-hidden className="motion-safe:animate-spin" /> : <GitHubMark />}
          {pending ? "Opening GitHub…" : "Create GitHub App"}
        </Button>
        <p className="text-sm text-muted-foreground">GitHub asks you to confirm the App&rsquo;s name, then comes back here. Nothing is installed on your repos yet.</p>
      </form>
      {/* GitHub's manifest flow wants a real form POST with one field, "manifest". */}
      <form ref={formRef} method="post" hidden aria-hidden>
        <input ref={manifestRef} type="hidden" name="manifest" />
      </form>
    </>
  );
}

/** post_url only when it is an http(s) URL: it becomes a form action. */
function safePostURL(url: string | undefined): string | null {
  if (!url) return null;
  try {
    const u = new URL(url);
    return u.protocol === "https:" || u.protocol === "http:" ? u.toString() : null;
  } catch {
    return null;
  }
}
