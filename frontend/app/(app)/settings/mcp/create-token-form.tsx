"use client";

import { zodResolver } from "@hookform/resolvers/zod";
import { useState } from "react";
import { useForm } from "react-hook-form";
import { toast } from "sonner";
import { z } from "zod";
import { Button } from "@/shared/ui/button";
import { CopyButton } from "@/shared/ui/copy-button";
import { Field } from "@/shared/ui/field";
import { Input } from "@/shared/ui/input";
import { createMcpToken } from "../../actions";

const schema = z.object({ name: z.string().trim().min(1, "Name the client this token is for.").max(60, "Keep it under 60 characters.") });

export function CreateTokenForm({ atLimit }: { atLimit: boolean }) {
  const [token, setToken] = useState<string | null>(null);
  const form = useForm<z.infer<typeof schema>>({ resolver: zodResolver(schema), defaultValues: { name: "" } });
  const { errors, isSubmitting } = form.formState;

  async function onSubmit({ name }: { name: string }) {
    const res = await createMcpToken(name);
    if (!res.ok || !res.data) {
      toast.error(res.error ?? "Could not create the token.");
      return;
    }
    setToken(res.data.token);
    form.reset();
  }

  return (
    <section aria-labelledby="new-token" className="card-base h-fit">
      <div className="card-header">
        <h2 id="new-token">New token</h2>
      </div>
      <form onSubmit={form.handleSubmit(onSubmit)} className="flex flex-col gap-4 p-4" noValidate>
        <Field id="token-name" label="Client name" hint="For example: Claude Code on my laptop." error={errors.name?.message}>
          {(a) => <Input {...a} {...form.register("name")} placeholder="Claude Code on laptop…" autoComplete="off" />}
        </Field>
        <Button type="submit" disabled={isSubmitting || atLimit}>
          {isSubmitting ? "Creating token…" : "Create token"}
        </Button>
        {atLimit ? <p className="text-sm text-muted-foreground">You have 20 tokens, the limit. Revoke one to add another.</p> : null}
      </form>
      {token ? (
        <output className="flex flex-col gap-2 border-t border-border bg-success/10 p-4">
          <span className="text-sm font-medium">Copy it now. It is shown only once.</span>
          <code className="break-all">{token}</code>
          <CopyButton value={token} label="Copy token" className="self-start" />
        </output>
      ) : null}
    </section>
  );
}
