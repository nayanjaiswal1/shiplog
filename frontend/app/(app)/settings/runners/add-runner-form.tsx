"use client";

import { zodResolver } from "@hookform/resolvers/zod";
import { TriangleAlert } from "lucide-react";
import { useState } from "react";
import { useForm } from "react-hook-form";
import { toast } from "sonner";
import { z } from "zod";
import { Button } from "@nayanjaiswal1/kit/ui/button";
import { CopyButton } from "@nayanjaiswal1/kit/ui/copy-button";
import { Field } from "@nayanjaiswal1/kit/ui/field";
import { Input } from "@nayanjaiswal1/kit/ui/input";
import { createRunner } from "../../tasks/actions";

const schema = z.object({ name: z.string().trim().min(1, "Name the cluster this runner runs in.").max(100, "Keep it under 100 characters.") });

const README = "https://github.com/nayanjaiswal1/shiplog/blob/main/deploy/runner/README.md";

/** Steps 2 and 3 of deploy/runner/README.md, with this runner's token and instance filled in. */
function installCommands(appUrl: string, token: string, instance: string): string {
  return [
    "kubectl apply -f deploy/runner/namespace.yaml",
    "kubectl -n shiplog-runner create secret generic shiplog-runner \\",
    `  --from-literal=SHIPLOG_RUNNER_TOKEN='${token}'`,
    "kubectl -n shiplog-runner create configmap shiplog-runner \\",
    `  --from-literal=SHIPLOG_URL='${appUrl}' \\`,
    "  --from-literal=SHIPLOG_PREVIEW_URL='https://{host}.<your preview domain>'",
    "kubectl -n shiplog-runner create configmap shiplog-runner-instance \\",
    `  --from-literal=instance='${instance}'`,
    "kubectl apply -k deploy/runner",
  ].join("\n");
}

export function AddRunnerForm({ appUrl }: { appUrl: string }) {
  const [created, setCreated] = useState<{ name: string; token: string; instance: string } | null>(null);
  const form = useForm<z.infer<typeof schema>>({ resolver: zodResolver(schema), defaultValues: { name: "" } });
  const { errors, isSubmitting } = form.formState;

  async function onSubmit({ name }: { name: string }) {
    const res = await createRunner(name);
    if (!res.ok || !res.data) {
      if (res.fieldErrors?.name) form.setError("name", { message: res.fieldErrors.name }, { shouldFocus: true });
      else toast.error(res.error ?? "Could not add the runner.");
      return;
    }
    setCreated({ name: res.data.runner.name, token: res.data.token, instance: res.data.runner.instance });
    form.reset();
  }

  const commands = created ? installCommands(appUrl, created.token, created.instance) : "";

  return (
    <section aria-labelledby="add-runner" className="card-base h-fit min-w-0">
      <div className="card-header">
        <h2 id="add-runner">Add runner</h2>
      </div>
      <form onSubmit={form.handleSubmit(onSubmit)} className="flex flex-col gap-4 p-4" noValidate>
        <Field id="runner-name" label="Name" hint="For example: home cluster." error={errors.name?.message}>
          {(a) => <Input {...a} {...form.register("name")} placeholder="home cluster…" autoComplete="off" />}
        </Field>
        <Button type="submit" disabled={isSubmitting}>
          {isSubmitting ? "Adding runner…" : "Add runner"}
        </Button>
      </form>
      {created ? (
        <output className="flex min-w-0 flex-col gap-3 border-t border-border p-4">
          <p className="alert-warning">
            <TriangleAlert aria-hidden className="mt-0.5 size-4 shrink-0 text-warning" />
            <span>Copy the token for {created.name} now. It will not be shown again; if you lose it, delete the runner and add a new one.</span>
          </p>
          <code className="break-all">{created.token}</code>
          <CopyButton value={created.token} label="Copy token" className="self-start" />
          <div className="flex items-center justify-between gap-2 pt-2">
            <h3>Install in your cluster</h3>
            <CopyButton value={commands} label="Copy commands" />
          </div>
          <pre className="whitespace-pre">
            <code>{commands}</code>
          </pre>
          <p className="text-sm text-muted-foreground">
            Run these from a shiplog checkout, with your preview domain filled in. The{" "}
            <a href={README} target="_blank" rel="noreferrer">
              runner guide
            </a>{" "}
            covers the wildcard DNS record and ingress.
          </p>
        </output>
      ) : null}
    </section>
  );
}
