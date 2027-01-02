import { Skeleton } from "@nayanjaiswal1/kit/ui/skeleton";

export default function Loading() {
  return (
    <div aria-busy="true" aria-label="Loading preview settings" className="flex flex-col gap-6">
      <div className="flex flex-col gap-2 pt-11 pb-2 lg:pt-8">
        <Skeleton className="h-7 w-40" />
        <Skeleton className="h-4 w-96 max-w-full" />
      </div>
      <div className="card-base flex flex-col gap-3 p-4 sm:flex-row sm:items-center sm:justify-between">
        <Skeleton className="h-4 w-full sm:w-96" />
        <Skeleton className="h-10 w-full sm:w-52" />
      </div>
      <div className="card-base grid gap-6 p-4 md:grid-cols-2">
        {[0, 1].map((i) => (
          <div key={i} className="flex flex-col gap-2">
            <Skeleton className="h-4 w-32" />
            <Skeleton className="h-4 w-56 max-w-full" />
          </div>
        ))}
      </div>
      <div className="card-base flex flex-col gap-4 p-4">
        {[0, 1, 2].map((i) => (
          <div key={i} className="flex items-center justify-between gap-3">
            <div className="flex flex-col gap-1.5">
              <Skeleton className="h-4 w-40" />
              <Skeleton className="h-3 w-56 max-w-full" />
            </div>
            <Skeleton className="h-9 w-36" />
          </div>
        ))}
      </div>
    </div>
  );
}
