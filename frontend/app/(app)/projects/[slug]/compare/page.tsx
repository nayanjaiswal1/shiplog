import type { Metadata } from "next";
import Link from "next/link";
import { ArrowLeft, ArrowRight, CircleAlert, CircleHelp, Tags } from "lucide-react";
import { apiGet, apiTry } from "@/shared/api/server";
import { Button } from "@/shared/ui/button";
import { EmptyState } from "@/shared/ui/empty-state";
import { PageHeader } from "@/shared/ui/page-header";
import { SegmentedTabs } from "@/shared/ui/segmented-tabs";
import { CATEGORIES, CATEGORY_ORDER } from "@/lib/categories";
import type { CompareResult, ProjectDetail } from "@/lib/types";
import { ChangeRow } from "./change-row";
import { FeatureList } from "./feature-list";
import { GapList } from "./gap-list";

type Props = {
  params: Promise<{ slug: string }>;
  searchParams: Promise<{ from?: string; to?: string; view?: string }>;
};

export const metadata: Metadata = { title: "Compare releases" };

export default async function ComparePage({ params, searchParams }: Props) {
  const { slug } = await params;
  const { from, to, view } = await searchParams;
  const { project, versions } = await apiGet<ProjectDetail>(`/api/projects/${encodeURIComponent(slug)}`);
  const pickFrom = from ?? versions[1]?.name ?? "";
  const pickTo = to ?? versions[0]?.name ?? "";
  const result =
    versions.length >= 2
      ? await apiTry<CompareResult>(
          `/api/projects/${encodeURIComponent(slug)}/compare?from=${encodeURIComponent(pickFrom)}&to=${encodeURIComponent(pickTo)}`,
        )
      : null;
  const data = result?.data;
  const multiRepo = project.repos.length > 1;

  return (
    <>
      <Link href={`/projects/${project.slug}`} className="mb-3 inline-flex min-h-11 items-center gap-1 text-sm text-muted-foreground lg:min-h-0">
        <ArrowLeft aria-hidden className="size-4" />
        {project.name}
      </Link>
      <PageHeader title="Compare releases" description="What shipped between two versions, per feature, with the gaps to close." />

      {versions.length < 2 ? (
        <div className="card-base">
          <EmptyState
            icon={<Tags />}
            title="Two versions needed"
            action={
              <Button asChild>
                <Link href={`/projects/${project.slug}`} className="hover:no-underline">
                  Go to the project
                </Link>
              </Button>
            }
          >
            Compare needs at least two semver tags (such as v1.1.0 and v1.2.0). Tag a release, then sync the project.
          </EmptyState>
        </div>
      ) : (
        <div className="flex flex-col gap-6">
          {/* A plain GET form: works without JavaScript and keeps the comparison in the URL. */}
          <form method="get" aria-label="Choose versions" className="card-base flex flex-wrap items-end gap-3 p-4">
            <VersionSelect name="from" label="From" value={pickFrom} versions={versions.map((v) => v.name)} />
            <ArrowRight aria-hidden className="mb-3.5 hidden size-4 text-muted-foreground sm:block" />
            <VersionSelect name="to" label="To" value={pickTo} versions={versions.map((v) => v.name)} />
            <Button type="submit" className="w-full sm:w-auto">
              Compare
            </Button>
          </form>

          {result && !result.ok ? (
            <p role="alert" className="alert-error">
              <CircleAlert aria-hidden className="mt-0.5 size-4 shrink-0" />
              {result.error}
            </p>
          ) : null}

          {data ? (
            <>
              <ReleaseStrip data={data} />
              <SegmentedTabs
                label="Compare views"
                param="view"
                initial={view}
                tabs={[
                  {
                    id: "features",
                    label: <TabLabel text="By feature" count={data.features.length} />,
                    content: <FeatureList features={data.features} rules={data.rules} showRepo={multiRepo} />,
                  },
                  { id: "gaps", label: <TabLabel text="Gaps" count={data.gaps.length} />, content: <GapList gaps={data.gaps} /> },
                  {
                    id: "unclassified",
                    label: <TabLabel text="Unclassified" count={data.unclassified.length} />,
                    content:
                      data.unclassified.length === 0 ? (
                        <div className="card-base">
                          <EmptyState icon={<CircleHelp />} title="Everything is classified">
                            Every PR in this range has a change type from its title, labels or files.
                          </EmptyState>
                        </div>
                      ) : (
                        <section aria-label="Unclassified PRs" className="card-base overflow-hidden">
                          <p className="card-header text-sm font-normal text-muted-foreground">
                            No conventional title, type label or telling file mix. Retitle them as feat:, fix: and so on to sort them.
                          </p>
                          <ul className="divide-y divide-border">
                            {data.unclassified.map((c) => (
                              <ChangeRow key={`${c.repo}#${c.number}`} change={c} rules={data.rules} showRepo={multiRepo} />
                            ))}
                          </ul>
                        </section>
                      ),
                  },
                ]}
              />
            </>
          ) : null}
        </div>
      )}
    </>
  );
}

/** The one loud element: the range in mono over a proportional bar of what shipped. */
function ReleaseStrip({ data }: { data: CompareResult }) {
  const present = CATEGORY_ORDER.filter((k) => data.summary[k] > 0);
  const skipped = data.repos.filter((r) => r.skipped);
  return (
    <section aria-label="Summary" className="card-base flex flex-col gap-5 p-5 sm:p-6">
      <div className="flex flex-wrap items-baseline gap-x-4 gap-y-1">
        <p className="flex items-center gap-3 font-mono text-2xl font-medium tracking-tight sm:text-3xl">
          <span className="text-muted-foreground">{data.from}</span>
          <ArrowRight aria-label="to" className="size-6 text-muted-foreground" />
          <span>{data.to}</span>
        </p>
        <p className="text-muted-foreground">
          <span className="font-semibold text-foreground tabular-nums">{data.summary.total}</span> merged PR{data.summary.total === 1 ? "" : "s"}
          {" · "}
          <span className="tabular-nums">{data.features.length}</span> feature{data.features.length === 1 ? "" : "s"}
          {" · "}
          <span className="tabular-nums">{data.gaps.length}</span> gap{data.gaps.length === 1 ? "" : "s"}
        </p>
      </div>
      {data.summary.total > 0 ? (
        <div aria-hidden className="flex h-3 gap-0.5 overflow-hidden rounded-pill">
          {present.map((k) => (
            <span key={k} className={CATEGORIES[k].bg} style={{ flexGrow: data.summary[k] }} />
          ))}
        </div>
      ) : null}
      <dl className="grid grid-cols-2 gap-x-6 gap-y-3 sm:grid-cols-3 lg:grid-cols-6">
        {CATEGORY_ORDER.map((k) => {
          const c = CATEGORIES[k];
          const Icon = c.icon;
          return (
            <div key={k} className="flex flex-col-reverse gap-0.5">
              <dt className={`flex items-center gap-1.5 text-sm ${c.text}`}>
                <Icon aria-hidden className="size-3.5" />
                {c.label}
              </dt>
              <dd className={`text-2xl font-semibold tabular-nums ${data.summary[k] ? "" : "text-muted-foreground/60"}`}>{data.summary[k]}</dd>
            </div>
          );
        })}
      </dl>
      {skipped.length ? (
        <p className="alert-warning">
          <CircleAlert aria-hidden className="mt-0.5 size-4 shrink-0 text-warning" />
          {skipped.map((r) => `${r.repo}: ${r.skipped}`).join(". ")}
        </p>
      ) : null}
    </section>
  );
}

function TabLabel({ text, count }: { text: string; count: number }) {
  return (
    <>
      {text}
      <span className="rounded-pill bg-muted px-1.5 text-xs tabular-nums text-muted-foreground">{count}</span>
    </>
  );
}

function VersionSelect({ name, label, value, versions }: { name: string; label: string; value: string; versions: string[] }) {
  return (
    <div className="flex min-w-36 flex-1 flex-col gap-1.5 sm:flex-none">
      <label htmlFor={name} className="text-sm font-medium">
        {label}
      </label>
      <select
        id={name}
        name={name}
        defaultValue={value}
        className="h-11 rounded-md border border-input bg-background px-3 font-mono text-sm shadow-card lg:h-10"
      >
        {versions.map((v) => (
          <option key={v} value={v}>
            {v}
          </option>
        ))}
      </select>
    </div>
  );
}
