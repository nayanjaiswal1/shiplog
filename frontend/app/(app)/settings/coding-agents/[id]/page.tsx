import type { Metadata } from "next";
import Link from "next/link";
import { notFound } from "next/navigation";
import { ArrowLeft, CircleAlert } from "lucide-react";
import { apiGet, apiTry } from "@nayanjaiswal1/kit/api/server";
import { EmptyState } from "@nayanjaiswal1/kit/ui/empty-state";
import { PageHeader } from "@nayanjaiswal1/kit/ui/page-header";
import type { AgentKey, AgentKeyUsage, Page } from "@/lib/types";
import { UUID } from "../../../tasks/ids";
import { limitsSummary } from "../rules";
import { UsageTable } from "./usage-table";

export const metadata: Metadata = { title: "Key usage" };

export default async function KeyUsagePage({ params }: { params: Promise<{ id: string }> }) {
  const { id } = await params;
  if (!UUID.test(id)) notFound();
  // No single-key route: the list holds every key the caller can see (see ../page.tsx).
  const [keys, usage] = await Promise.all([apiGet<Page<AgentKey>>("/api/agent-keys"), apiTry<Page<AgentKeyUsage>>(`/api/agent-keys/${id}/usage`)]);
  const key = (keys.items ?? []).find((k) => k.id === id);
  if (!key || usage.status === 404) notFound();

  return (
    <>
      <Link href="/settings/coding-agents" className="mb-3 inline-flex min-h-11 items-center gap-1 text-sm text-muted-foreground lg:min-h-0">
        <ArrowLeft aria-hidden className="size-4" />
        Coding agents
      </Link>
      <PageHeader
        title={`${key.name} usage`}
        description={`…${key.last4}, ${key.scope === "workspace" ? "workspace key" : "your key"}. ${limitsSummary(key.limits)}. Tokens per day in UTC.`}
      />
      {usage.ok && usage.data ? (
        <UsageTable id={id} initial={{ items: usage.data.items ?? [], next_cursor: usage.data.next_cursor ?? "" }} />
      ) : (
        <div role="alert" className="card-base">
          <EmptyState icon={<CircleAlert />} title={usage.status === 403 ? "Only the key's managers see its usage" : "Could not load the usage"}>
            {usage.status === 403 ? "Owners and admins see a workspace key's usage; a personal key's usage is only for its owner." : (usage.error ?? "Reload the page to try again.")}
          </EmptyState>
        </div>
      )}
    </>
  );
}
