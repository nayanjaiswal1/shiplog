"use client";

import { zodResolver } from "@hookform/resolvers/zod";
import { useRouter } from "next/navigation";
import { useForm } from "react-hook-form";
import { toast } from "sonner";
import { z } from "zod";
import { Button } from "@/shared/ui/button";
import { Card } from "@/shared/ui/card";
import { Field } from "@/shared/ui/field";
import { Textarea } from "@/shared/ui/textarea";
import { importProjects } from "../../actions";

const EXAMPLE = `projects:
  checkout:
    name: Checkout
    repos: [acme/checkout-api, acme/checkout-web]
    components: { api: "api/**" }`;

const schema = z.object({ yaml: z.string().trim().min(1, "Paste the contents of shiplog.yml.") });

export function ImportForm() {
  const router = useRouter();
  const form = useForm<z.infer<typeof schema>>({ resolver: zodResolver(schema), defaultValues: { yaml: "" } });
  const { errors, isSubmitting } = form.formState;

  async function onSubmit({ yaml }: { yaml: string }) {
    const res = await importProjects(yaml);
    if (!res.ok) {
      // The server reports file:line problems, one per line.
      form.setError("yaml", { message: res.error ?? "Import failed." }, { shouldFocus: true });
      return;
    }
    const slugs = res.data?.slugs ?? [];
    toast.success(`Imported ${slugs.length} project${slugs.length === 1 ? "" : "s"}`);
    router.push(slugs.length === 1 ? `/projects/${slugs[0]}` : "/projects");
  }

  return (
    <Card as="section" aria-label="Import shiplog.yml" className="p-5 sm:p-6">
      <form onSubmit={form.handleSubmit(onSubmit)} className="flex flex-col gap-5" noValidate>
        <Field id="yaml" label="shiplog.yml" hint="Projects with the same slug are updated to match the file." error={errors.yaml?.message}>
          {(a) => <Textarea {...a} {...form.register("yaml")} rows={10} placeholder={EXAMPLE} spellCheck={false} className="font-mono text-xs leading-5 whitespace-pre" />}
        </Field>
        <div className="flex justify-end">
          <Button type="submit" disabled={isSubmitting}>
            {isSubmitting ? "Importing…" : "Import projects"}
          </Button>
        </div>
      </form>
    </Card>
  );
}
