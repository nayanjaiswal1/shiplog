import type { Metadata } from "next";
import { KeyRound, Unplug } from "lucide-react";
import { apiGet } from "@nayanjaiswal1/kit/api/server";
import { CopyButton } from "@nayanjaiswal1/kit/ui/copy-button";
import { EmptyState } from "@nayanjaiswal1/kit/ui/empty-state";
import { PageHeader } from "@nayanjaiswal1/kit/ui/page-header";
import { RelativeTime } from "@/components/relative-time";
import { APP_URL } from "@/lib/app-url";
import type { McpToken, OAuthGrant } from "@/lib/types";
import { revokeMcpToken, revokeOAuthGrant } from "../../actions";
import { CreateTokenForm } from "./create-token-form";
import { RevokeButton } from "./revoke-button";

export const metadata: Metadata = { title: "MCP access" };

const TOOLS = [
  ["list_projects", "Your projects, repos and last sync."],
  ["compare_releases", "What changed between two versions, per feature, with gaps."],
  ["get_change", "One PR: classification, files, linked issues, release."],
  ["feature_status", "When a feature first shipped and whether it is tested and documented."],
  ["find_gaps", "Features without tests or docs, failing CI, open issues."],
] as const;

export default async function McpPage() {
  // The API caps tokens at 20 and connected apps at 50 per user, so one page holds them all.
  const [{ items }, { items: apps }] = await Promise.all([
    apiGet<{ items: McpToken[] }>("/api/mcp-tokens"),
    apiGet<{ items: OAuthGrant[] }>("/api/oauth/grants"),
  ]);
  const endpoint = `${APP_URL}/mcp`;
  const command = `claude mcp add --transport http shiplog ${endpoint} \\\n  --header "Authorization: Bearer <token>"`;

  return (
    <>
      <PageHeader title="MCP access" description="Let ChatGPT, Claude, Cursor or Copilot read this workspace's projects and write release notes from the same facts. A token or connected app reads only the workspace it was created for." />
      <div className="grid gap-6 lg:grid-cols-[minmax(0,1fr)_20rem]">
        <div className="flex min-w-0 flex-col gap-6">
          <section aria-labelledby="connect" className="card-base">
            <div className="card-header">
              <h2 id="connect">Connect a client</h2>
            </div>
            <div className="flex flex-col gap-4 p-4">
              <dl className="grid gap-x-4 gap-y-2 text-sm sm:grid-cols-[8rem_minmax(0,1fr)]">
                <dt className="text-muted-foreground">Endpoint</dt>
                <dd className="flex min-w-0 items-center gap-2">
                  <code className="truncate">{endpoint}</code>
                  <CopyButton value={endpoint} label="Copy URL" />
                </dd>
                <dt className="text-muted-foreground">Transport</dt>
                <dd>Streamable HTTP</dd>
                <dt className="text-muted-foreground">Auth</dt>
                <dd>
                  OAuth sign-in, or <code>Authorization: Bearer &lt;token&gt;</code>
                </dd>
              </dl>
              <div className="flex flex-col gap-1">
                <h3>ChatGPT, claude.ai and other remote apps</h3>
                <p className="text-sm text-muted-foreground">
                  Add a custom connector with the endpoint URL above. The app sends you here to sign in and pick a workspace; no token to copy.
                </p>
              </div>
              <div className="flex flex-col gap-2">
                <div className="flex items-center justify-between gap-2">
                  <h3>Claude Code</h3>
                  <CopyButton value={command.replace("\\\n  ", "")} label="Copy command" />
                </div>
                <pre>
                  <code>{command}</code>
                </pre>
              </div>
              <div className="flex flex-col gap-2">
                <h3>Tools</h3>
                <ul className="divide-y divide-border rounded-md border border-border text-sm">
                  {TOOLS.map(([name, text]) => (
                    <li key={name} className="flex flex-col gap-0.5 px-3 py-2 sm:flex-row sm:gap-4">
                      <code className="w-fit shrink-0 sm:w-40">{name}</code>
                      <span className="text-muted-foreground">{text}</span>
                    </li>
                  ))}
                </ul>
                <p className="text-sm text-muted-foreground">
                  Prompts: release notes, what changed, retest plan, feature doc, test cases from a PR. Read-only: no tool writes to GitHub.
                </p>
              </div>
            </div>
          </section>

          <section aria-labelledby="tokens" className="card-base overflow-hidden">
            <div className="card-header">
              <h2 id="tokens">Tokens</h2>
              <span className="text-sm text-muted-foreground tabular-nums">{items.length} of 20</span>
            </div>
            {items.length === 0 ? (
              <EmptyState icon={<KeyRound />} title="No tokens yet">
                Create a token, then paste it into your MCP client. Each client should get its own.
              </EmptyState>
            ) : (
              <div className="table-cards">
                <table className="data-table">
                  <thead>
                    <tr>
                      <th scope="col">Name</th>
                      <th scope="col">Created</th>
                      <th scope="col">Last used</th>
                      <th scope="col">
                        <span className="sr-only">Actions</span>
                      </th>
                    </tr>
                  </thead>
                  <tbody>
                    {items.map((t) => (
                      <tr key={t.id}>
                        <td className="font-medium">{t.name}</td>
                        <td data-label="Created" className="text-muted-foreground">
                          <RelativeTime iso={t.created_at} />
                        </td>
                        <td data-label="Last used" className="text-muted-foreground">
                          {t.last_used_at ? <RelativeTime iso={t.last_used_at} /> : "Never"}
                        </td>
                        <td className="text-right">
                          <RevokeButton
                            name={t.name}
                            confirm={`Revoke "${t.name}"? Clients using it stop working at once. This cannot be undone.`}
                            revoke={revokeMcpToken.bind(null, t.id)}
                          />
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
          </section>

          <section aria-labelledby="apps" className="card-base overflow-hidden">
            <div className="card-header">
              <h2 id="apps">Connected apps</h2>
              <span className="text-sm text-muted-foreground tabular-nums">{apps.length} of 50</span>
            </div>
            {apps.length === 0 ? (
              <EmptyState icon={<Unplug />} title="No connected apps">
                Add shiplog as a custom connector in ChatGPT or claude.ai. Apps you approve show here, across all your workspaces.
              </EmptyState>
            ) : (
              <div className="table-cards">
                <table className="data-table">
                  <thead>
                    <tr>
                      <th scope="col">App</th>
                      <th scope="col">Workspace</th>
                      <th scope="col">Connected</th>
                      <th scope="col">Last used</th>
                      <th scope="col">
                        <span className="sr-only">Actions</span>
                      </th>
                    </tr>
                  </thead>
                  <tbody>
                    {apps.map((g) => (
                      <tr key={g.id}>
                        <td>
                          <span className="flex min-w-0 flex-col">
                            <span className="truncate font-medium">{g.client_name}</span>
                            <span className="truncate text-xs text-muted-foreground">{g.redirect_host}</span>
                          </span>
                        </td>
                        <td data-label="Workspace" className="min-w-0 truncate">
                          {g.workspace_name}
                        </td>
                        <td data-label="Connected" className="text-muted-foreground">
                          <RelativeTime iso={g.created_at} />
                        </td>
                        <td data-label="Last used" className="text-muted-foreground">
                          {g.last_used_at ? <RelativeTime iso={g.last_used_at} /> : "Never"}
                        </td>
                        <td className="text-right">
                          <RevokeButton
                            name={g.client_name}
                            confirm={`Revoke ${g.client_name}'s access to ${g.workspace_name}? It stops working at once and must be connected again.`}
                            revoke={revokeOAuthGrant.bind(null, g.id)}
                          />
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
          </section>
        </div>
        <CreateTokenForm atLimit={items.length >= 20} />
      </div>
    </>
  );
}
