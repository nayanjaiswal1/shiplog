import type { Metadata } from "next";
import { CircleAlert } from "lucide-react";
import { GitHubMark } from "@/components/github-mark";
import { Logo } from "@/components/logo";
import { apiTry } from "@nayanjaiswal1/kit/api/server";
import { AuthPageShell } from "@nayanjaiswal1/kit/auth/auth-shell";
import { signInErrorMessage } from "@nayanjaiswal1/kit/auth/errors";
import { Button } from "@nayanjaiswal1/kit/ui/button";
import { BrandPanel } from "./brand-panel";
import { DevLoginButton } from "./dev-login-button";

export const metadata: Metadata = { title: "Sign in" };

export default async function LoginPage({ searchParams }: { searchParams: Promise<{ error?: string; next?: string }> }) {
  const { error: errorCode, next } = await searchParams;
  const error = signInErrorMessage(errorCode);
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
            {error}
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
            {/* A full navigation, not a page: /auth/github keeps `next`, the API sets the OAuth state cookie and redirects to GitHub. */}
            {/* eslint-disable-next-line nextjs/no-html-link-for-pages -- /auth/github is a route handler redirect, not a Next page */}
            <a href={next ? `/auth/github?next=${encodeURIComponent(next)}` : "/auth/github"} className="hover:no-underline">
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
