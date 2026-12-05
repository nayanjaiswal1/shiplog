import type { Metadata } from "next";
import Link from "next/link";
import { redirect } from "next/navigation";
import { CircleAlert } from "lucide-react";
import { Logo } from "@/components/logo";
import { apiTry } from "@nayanjaiswal1/kit/api/server";
import { AuthPageShell } from "@nayanjaiswal1/kit/auth/auth-shell";
import { Button } from "@nayanjaiswal1/kit/ui/button";
import type { OAuthRequest, Workspaces } from "@/lib/types";
import { BrandPanel } from "../../login/brand-panel";
import { ConsentForm } from "./consent-form";

export const metadata: Metadata = { title: "Connect an app" };

const FIELDS = ["client_id", "redirect_uri", "response_type", "code_challenge", "code_challenge_method", "state", "resource"] as const;

/** Either the request to show, or an error the API wants sent back to the client. */
interface Details {
  client_name?: string;
  redirect_host?: string;
  deny_url?: string;
  redirect_url?: string;
}

const FOOTER = "Read-only: connected apps see projects, releases and gaps, never your GitHub token.";

function Problem({ message }: { message: string }) {
  return (
    <div className="flex flex-col gap-4">
      <p role="alert" className="alert-error">
        <CircleAlert aria-hidden className="mt-0.5 size-4 shrink-0" />
        {message}
      </p>
      <Button asChild variant="outline">
        <Link href="/projects" className="hover:no-underline">
          Go to projects
        </Link>
      </Button>
    </div>
  );
}

/** The OAuth consent screen a remote MCP client (ChatGPT, claude.ai) sends the user to. */
export default async function AuthorizePage({ searchParams }: { searchParams: Promise<Record<string, string | string[] | undefined>> }) {
  const params = await searchParams;
  const request = Object.fromEntries(FIELDS.map((k) => [k, typeof params[k] === "string" ? params[k] : ""])) as unknown as OAuthRequest;
  const [details, workspaces] = await Promise.all([
    apiTry<Details>(`/api/oauth/authorize?${new URLSearchParams({ ...request })}`),
    apiTry<Workspaces>("/api/workspaces"),
  ]);
  if (details.ok && details.data?.redirect_url) redirect(details.data.redirect_url);

  const shell = { brand: <Logo />, panel: <BrandPanel />, footer: FOOTER };
  if (!details.ok || !details.data?.deny_url) {
    return (
      <AuthPageShell {...shell} title="Can't connect this app">
        <Problem message={details.error ?? "This connection link is not valid. Start connecting again from your AI app."} />
      </AuthPageShell>
    );
  }
  if (!workspaces.ok || !workspaces.data) {
    return (
      <AuthPageShell {...shell} title="Connect an app">
        <Problem message={workspaces.error ?? "Could not load your workspaces. Reload the page to try again."} />
      </AuthPageShell>
    );
  }
  const { client_name: name = "An app", redirect_host: host = "", deny_url: denyUrl } = details.data;
  return (
    <AuthPageShell
      {...shell}
      title="Connect an app"
      description={
        <>
          <strong className="font-semibold text-foreground [overflow-wrap:anywhere]">{name}</strong> wants to read shiplog for you over MCP.
        </>
      }
    >
      <ConsentForm request={request} workspaces={workspaces.data.items} denyUrl={denyUrl} host={host} />
    </AuthPageShell>
  );
}
