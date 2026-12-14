import type { Metadata } from "next";
import { CircleAlert } from "lucide-react";
import { GitHubMark } from "@/components/github-mark";
import { Logo } from "@/components/logo";
import { apiTry } from "@/shared/api/server";
import { AuthPageShell } from "@/shared/auth/auth-shell";
import { Button } from "@/shared/ui/button";
import { BrandPanel } from "./brand-panel";
import { DevLoginButton } from "./dev-login-button";

export const metadata: Metadata = { title: "Sign in" };

const ERRORS: Record<string, string> = {
  state_mismatch: "The sign-in link expired. Start again.",
  missing_code: "GitHub sign-in was cancelled.",
  account_error: "Could not read your GitHub account. Start again.",
  missing_token: "The sign-in link expired. Start again.",
  exchange_failed: "Sign-in could not be completed. Start again.",
};

export default async function LoginPage({ searchParams }: { searchParams: Promise<{ error?: string; next?: string }> }) {
  const { error, next } = await searchParams;
  const methods = await apiTry<{ github: boolean; dev: boolean }>("/api/auth/methods");

  return (
    <AuthPageShell
      brand={<Logo />}
      panel={<BrandPanel />}
      title="Sign in to shiplog"
      description="Use your GitHub account. shiplog reads the repos you add to a project."
      footer="Access stays read-only: shiplog asks GitHub for repo and profile read access."
    >
      <div className="flex flex-col gap-4">
        {error ? (
          <p role="alert" className="alert-error">
            <CircleAlert aria-hidden className="mt-0.5 size-4 shrink-0" />
            {ERRORS[error] ?? "Sign-in failed. Start again."}
          </p>
        ) : null}
        {!methods.ok ? (
          <p role="alert" className="alert-error">
            <CircleAlert aria-hidden className="mt-0.5 size-4 shrink-0" />
            The shiplog server is not reachable. Start the backend, then reload this page.
          </p>
        ) : null}
        {methods.data?.github ? (
          <Button asChild size="lg">
            {/* A full navigation, not a page: the API sets the OAuth state cookie and redirects to GitHub. */}
            {/* eslint-disable-next-line nextjs/no-html-link-for-pages -- /api/auth/github is an API redirect, not a Next page */}
            <a href="/api/auth/github" className="hover:no-underline">
              <GitHubMark />
              Continue with GitHub
            </a>
          </Button>
        ) : null}
        {methods.data?.dev ? (
          <div className="flex flex-col gap-3">
            <DevLoginButton next={next ?? null} primary={!methods.data.github} />
            <p className="text-sm text-muted-foreground">
              Local development only. Signs you in as the account behind <code>gh auth token</code> on this machine.
            </p>
          </div>
        ) : null}
        {methods.ok && !methods.data?.github && !methods.data?.dev ? (
          <p className="alert-warning">
            No sign-in method is set up. Set SHIPLOG_GITHUB_CLIENT_ID and SHIPLOG_GITHUB_CLIENT_SECRET, or run locally with SHIPLOG_DEV=1.
          </p>
        ) : null}
      </div>
    </AuthPageShell>
  );
}
