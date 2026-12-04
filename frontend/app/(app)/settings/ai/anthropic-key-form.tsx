"use client";

import { zodResolver } from "@hookform/resolvers/zod";
import { KeyRound } from "lucide-react";
import { useTransition } from "react";
import { useForm } from "react-hook-form";
import { toast } from "sonner";
import { z } from "zod";
import { Button } from "@nayanjaiswal1/kit/ui/button";
import { Field } from "@nayanjaiswal1/kit/ui/field";
import { Input } from "@nayanjaiswal1/kit/ui/input";
import type { AnthropicKeyStatus } from "@/lib/types";
import { deleteAnthropicKey, saveAnthropicKey } from "../../actions";

const schema = z.object({ apiKey: z.string().trim().startsWith("sk-ant-", "Paste an Anthropic API key; it starts with sk-ant-.").max(300) });

export function AnthropicKeyForm({ status }: { status: AnthropicKeyStatus }) {
  const [removing, startRemove] = useTransition();
  const form = useForm<z.infer<typeof schema>>({ resolver: zodResolver(schema), defaultValues: { apiKey: "" } });
  const { errors, isSubmitting } = form.formState;

  async function onSubmit({ apiKey }: { apiKey: string }) {
    const res = await saveAnthropicKey(apiKey);
    if (!res.ok) {
      if (res.fieldErrors?.api_key) form.setError("apiKey", { message: res.fieldErrors.api_key });
      else toast.error(res.error ?? "Could not save the key.");
      return;
    }
    form.reset();
    toast.success("Key saved");
  }

  return (
    <section aria-labelledby="key" className="card-base h-fit">
      <div className="card-header">
        <h2 id="key">Anthropic API key</h2>
        <span className={`chip ${status.configured ? "chip-success" : "chip-muted"}`}>
          <span aria-hidden className="size-1.5 rounded-pill bg-current" />
          {status.configured ? "Saved" : "Not set"}
        </span>
      </div>
      <div className="flex flex-col gap-4 p-4">
        {status.configured ? (
          <div className="flex flex-wrap items-center justify-between gap-2 rounded-md bg-muted px-3 py-2 text-sm">
            <span className="flex items-center gap-2">
              <KeyRound aria-hidden className="size-4 text-muted-foreground" />
              <code>{status.hint}</code>
            </span>
            <Button
              variant="ghost"
              size="sm"
              disabled={removing}
              onClick={() => {
                if (!window.confirm("Remove your Anthropic key? Test runs stop working until you add one again.")) return;
                startRemove(async () => {
                  const res = await deleteAnthropicKey();
                  if (res.ok) toast.success("Key removed");
                  else toast.error(res.error ?? "Could not remove the key.");
                });
              }}
            >
              {removing ? "Removing…" : "Remove"}
            </Button>
          </div>
        ) : null}
        <form onSubmit={form.handleSubmit(onSubmit)} className="flex flex-col gap-4" noValidate>
          <Field
            id="api-key"
            label={status.configured ? "Replace key" : "API key"}
            hint="Checked with Anthropic before it is saved."
            error={errors.apiKey?.message}
          >
            {(a) => <Input {...a} {...form.register("apiKey")} type="password" placeholder="sk-ant-…" autoComplete="off" spellCheck={false} />}
          </Field>
          <Button type="submit" disabled={isSubmitting} className="self-start">
            {isSubmitting ? "Checking key…" : "Save key"}
          </Button>
        </form>
      </div>
    </section>
  );
}
