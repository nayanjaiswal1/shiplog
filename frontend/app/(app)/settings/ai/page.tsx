import type { Metadata } from "next";
import { apiGet } from "@nayanjaiswal1/kit/api/server";
import { PageHeader } from "@nayanjaiswal1/kit/ui/page-header";
import type { AnthropicKeyStatus } from "@/lib/types";
import { AnthropicKeyForm } from "./anthropic-key-form";

export const metadata: Metadata = { title: "AI testing" };

export default async function AiSettingsPage() {
  const status = await apiGet<AnthropicKeyStatus>("/api/settings/anthropic-key");
  return (
    <>
      <PageHeader title="AI testing" description="Claude writes and runs browser tests for your projects. Runs use your own Anthropic API key and bill your Anthropic account." />
      <div className="grid gap-6 lg:grid-cols-[minmax(0,1fr)_20rem]">
        <AnthropicKeyForm status={status} />
        <section aria-labelledby="how" className="card-base h-fit">
          <div className="card-header">
            <h2 id="how">How it works</h2>
          </div>
          <ol className="flex list-decimal flex-col gap-2 p-4 pl-8 text-sm text-muted-foreground">
            <li>Create a key in the Anthropic Console under API keys, then paste it here.</li>
            <li>Open a project, then Tests. Set the site URL and an optional test account.</li>
            <li>Generate tests, run them, or chat with the browser agent.</li>
          </ol>
          <p className="border-t border-border p-4 text-sm text-muted-foreground">
            The key is stored encrypted and never shown again. Each test step is one Claude call; the run page shows the tokens it used.
          </p>
        </section>
      </div>
    </>
  );
}
