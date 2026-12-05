import type { Metadata } from "next";
import Link from "next/link";
import { redirect } from "next/navigation";
import { ArrowLeft } from "lucide-react";
import { PageHeader } from "@nayanjaiswal1/kit/ui/page-header";
import { SegmentedTabs } from "@nayanjaiswal1/kit/ui/segmented-tabs";
import { CreateProjectForm } from "./create-project-form";
import { activeWorkspace, canManage } from "@/lib/workspace";
import { ImportForm } from "./import-form";

export const metadata: Metadata = { title: "New project" };

export default async function NewProjectPage({ searchParams }: { searchParams: Promise<{ mode?: string }> }) {
  const { mode } = await searchParams;
  // Members cannot create projects; the API refuses too.
  if (!canManage(await activeWorkspace())) redirect("/projects");
  return (
    <div className="max-w-2xl">
      <Link href="/projects" className="mb-3 inline-flex min-h-11 items-center gap-1 text-sm text-muted-foreground lg:min-h-0">
        <ArrowLeft aria-hidden className="size-4" />
        Projects
      </Link>
      <PageHeader title="New project" description="Name it, add the repos that release together, then sync." />
      <SegmentedTabs
        label="How to add"
        param="mode"
        initial={mode}
        tabs={[
          { id: "create", label: "Create", content: <CreateProjectForm /> },
          { id: "import", label: "Import shiplog.yml", content: <ImportForm /> },
        ]}
      />
    </div>
  );
}
