import type { Metadata } from "next";
import { KeyRound } from "lucide-react";
import { apiGet } from "@/shared/api/server";
import { CopyButton } from "@/shared/ui/copy-button";
import { EmptyState } from "@/shared/ui/empty-state";
import { PageHeader } from "@/shared/ui/page-header";
import { RelativeTime } from "@/components/relative-time";
import type { McpToken } from "@/lib/types";
import { CreateTokenForm } from "./create-token-form";
import { RevokeTokenButton } from "./revoke-token-button";

export const metadata: Metadata = { title: "MCP access" };

const TOOLS = [
  ["list_projects", "Your projects, repos and last sync."],
  ["compare_releases", "What changed between two versions, per feature, with gaps."],
  ["get_change", "One PR: classification, files, linked issues, release."],
  ["feature_status", "When a feature first shipped and whether it is tested and documented."],
  ["find_gaps", "Features without tests or docs, failing CI, open issues."],
] as const;

export default async function McpPage() {
  // The API caps tokens at 20 per user, so one page holds them all.
  const { items } = await apiGet<{ items: McpToken[] }>("/api/mcp-tokens");
  const endpoint = `${process.env.APP_URL ?? "http://localhost:3000"}/mcp`;
  const command = `claude mcp add --transport http shiplog ${endpoint} \\\n  --header "Authorization: Bearer <token>"`;

  return (
    <>
      <PageHeader title="MCP access" description="Let Claude, Cursor or Copilot read your projects and write release notes from the same facts." />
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
                  <code>Authorization: Bearer &lt;token&gt;</code>
                </dd>
              </dl>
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
                          <RevokeTokenButton id={t.id} name={t.name} />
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
