import type { Metadata } from "next";
import Link from "next/link";
import { CircleAlert, CircleCheck, ExternalLink, Info, RotateCw } from "lucide-react";
import { apiTry } from "@nayanjaiswal1/kit/api/server";
import { AuthPageShell } from "@nayanjaiswal1/kit/auth/auth-shell";
import { Button } from "@nayanjaiswal1/kit/ui/button";
import { GitHubMark } from "@/components/github-mark";
import { Logo } from "@/components/logo";
import type { SetupApp, SetupStatus } from "@/lib/types";
import { BrandPanel } from "../login/brand-panel";
import { RestartWait } from "./restart-wait";
import { SetupForm } from "./setup-form";
import { appSettingsURL, callbackErrorMessage } from "./setup";

export const metadata: Metadata = { title: "Set up shiplog" };

/** The first-run page of a self-hosted install (public; contracts m7 §8.1). */
export default async function SetupPage({ searchParams }: { searchParams: Promise<{ done?: string; error?: string }> }) {
  const { done, error } = await searchParams;
  const res = await apiTry<SetupStatus>("/api/setup");
  const status = res.ok ? res.data : undefined;
  const ready = status?.mode === "ready";

  if (done === "1") {
    return (
      <Shell title={ready ? "Your GitHub App is ready" : "Finishing setup"} description={ready ? "GitHub made the App and shiplog now uses it." : "GitHub made the App. shiplog restarts to use it."}>
        <RestartWait ready={ready} />
        {ready ? (
          <>
            <SignIn />
            {status.app ? <ExpireTokensNote app={status.app} /> : null}
            <p className="text-sm text-muted-foreground">After you sign in, install the App on the repos you want previews of. Getting started lists what is left.</p>
          </>
        ) : null}
      </Shell>
    );
  }

  if (!status) {
    return (
      <Shell title="Set up shiplog">
        <p role="alert" className="alert-error">
          <CircleAlert aria-hidden className="mt-0.5 size-4 shrink-0" />
          The shiplog server is not reachable. Check that it is running, then reload this page.
        </p>
        <Button asChild variant="outline">
          <Link href="/setup" className="hover:no-underline">
            <RotateCw aria-hidden />
            Reload
          </Link>
        </Button>
      </Shell>
    );
  }

  const callbackError = error ? (
    <p role="alert" className="alert-error">
      <CircleAlert aria-hidden className="mt-0.5 size-4 shrink-0" />
      <span>
        {callbackErrorMessage(error)}
        {ready ? null : " Use the form below to try again."}
      </span>
    </p>
  ) : null;

  if (ready) {
    return (
      <Shell title="Setup is done" description="shiplog has its GitHub App. Sign in to add projects.">
        {callbackError}
        {status.app ? (
          <AppSummary app={status.app} />
        ) : (
          <p className="text-sm text-muted-foreground">GitHub is configured through the SHIPLOG_GITHUB_* settings of this install.</p>
        )}
        <Button asChild size="lg">
          <Link href="/login" className="hover:no-underline">
            Go to sign in
          </Link>
        </Button>
        {status.app ? <ExpireTokensNote app={status.app} /> : null}
        {status.webhooks ? null : <NoWebhooksNote />}
      </Shell>
    );
  }

  return (
    <Shell title="Set up shiplog" description="Create the GitHub App this install signs in with and reads repos through. It takes one confirmation on GitHub.">
      {callbackError}
      {status.setup_open ? (
        <SetupForm />
      ) : (
        <p className="alert-warning">
          <Info aria-hidden className="mt-0.5 size-4 shrink-0 text-warning" />
          <span>
            Setup is locked: this install has no setup token. Run <code>deploy/local/install.sh</code> again, or set <code>SHIPLOG_SETUP_TOKEN</code> (32 characters or more) and restart shiplog.
          </span>
        </p>
      )}
      {status.webhooks ? null : <NoWebhooksNote />}
    </Shell>
  );
}

function Shell({ title, description, children }: { title: string; description?: string; children: React.ReactNode }) {
  return (
    <AuthPageShell brand={<Logo />} panel={<BrandPanel />} title={title} description={description}>
      <div className="flex flex-col gap-4">{children}</div>
    </AuthPageShell>
  );
}

function SignIn() {
  return (
    <Button asChild size="lg">
      {/* A full navigation: /auth/github is a route handler that redirects to GitHub. */}
      {/* eslint-disable-next-line nextjs/no-html-link-for-pages -- /auth/github is a route handler redirect, not a Next page */}
      <a href="/auth/github" className="hover:no-underline">
        <GitHubMark />
        Sign in with GitHub
      </a>
    </Button>
  );
}

function AppSummary({ app }: { app: SetupApp }) {
  return (
    <div className="card-base flex min-w-0 items-start gap-3 p-4 text-sm">
      <CircleCheck aria-hidden className="mt-0.5 size-4 shrink-0 text-success" />
      <div className="flex min-w-0 flex-col gap-1">
        <a href={app.html_url} target="_blank" rel="noreferrer" className="inline-flex min-w-0 items-center gap-1 font-medium">
          <span className="truncate">{app.slug}</span>
          <ExternalLink aria-hidden className="size-3.5 shrink-0" />
          <span className="sr-only">(opens GitHub in a new tab)</span>
        </a>
        <span className="text-muted-foreground">
          Owned by {app.owner_type === "Organization" ? "the organization" : "the account"} <span className="break-all">@{app.owner_login}</span>
        </span>
      </div>
    </div>
  );
}

/** GitHub Apps expire sign-ins after 8 hours unless this is off; the manifest cannot set it (contracts m7 §12). */
function ExpireTokensNote({ app }: { app: SetupApp }) {
  return (
    <p className="alert-warning">
      <Info aria-hidden className="mt-0.5 size-4 shrink-0 text-warning" />
      <span>
        One setting to change on GitHub: in the{" "}
        <a href={appSettingsURL(app)} target="_blank" rel="noreferrer">
          App&rsquo;s settings
          <span className="sr-only"> (opens in a new tab)</span>
        </a>
        , turn off &ldquo;Expire user authorization tokens&rdquo;. Otherwise everyone is signed out every 8 hours.
      </span>
    </p>
  );
}

function NoWebhooksNote() {
  return (
    <p className="flex items-start gap-2 text-sm text-muted-foreground">
      <Info aria-hidden className="mt-0.5 size-4 shrink-0" />
      GitHub cannot reach this address, so the App has no webhook. shiplog checks for new and updated PRs every minute instead.
    </p>
  );
}
