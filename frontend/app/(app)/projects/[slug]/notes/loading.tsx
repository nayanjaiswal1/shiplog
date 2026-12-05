import { Skeleton } from "@nayanjaiswal1/kit/ui/skeleton";

export default function Loading() {
  return (
    <div aria-busy="true" aria-label="Loading release notes" className="flex flex-col gap-6">
      <div className="flex flex-col gap-2 pt-11 pb-2 lg:pt-8">
        <Skeleton className="h-7 w-48" />
        <Skeleton className="h-4 w-96 max-w-full" />
      </div>
      <Skeleton className="h-20 rounded-lg" />
      <div className="grid gap-6 lg:grid-cols-[minmax(0,1fr)_20rem]">
        <div className="card-base flex flex-col gap-3 p-4">
          <Skeleton className="h-6 w-40" />
          {[0, 1, 2, 3, 4, 5, 6, 7].map((i) => (
            <Skeleton key={i} className={i % 3 === 0 ? "h-4 w-32" : "h-4 w-full"} />
          ))}
          <Skeleton className="mt-2 h-10 w-72 max-w-full" />
        </div>
        <div className="flex flex-col gap-6">
          <Skeleton className="h-48 rounded-lg" />
          <Skeleton className="h-40 rounded-lg" />
        </div>
      </div>
    </div>
  );
}
