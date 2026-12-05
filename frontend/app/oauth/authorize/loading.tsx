import { Logo } from "@/components/logo";
import { AuthPageShell } from "@nayanjaiswal1/kit/auth/auth-shell";
import { Skeleton } from "@nayanjaiswal1/kit/ui/skeleton";
import { BrandPanel } from "../../login/brand-panel";

export default function Loading() {
  return (
    <AuthPageShell brand={<Logo />} panel={<BrandPanel />} title="Connect an app">
      <div aria-busy="true" aria-label="Loading" className="flex flex-col gap-4">
        <Skeleton className="h-4 w-64 max-w-full" />
        <Skeleton className="h-16 w-full" />
        <Skeleton className="h-16 w-full" />
        <Skeleton className="h-24 w-full" />
        <Skeleton className="h-11 w-full" />
      </div>
    </AuthPageShell>
  );
}
