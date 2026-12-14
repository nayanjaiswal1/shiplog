import { Skeleton } from "@/shared/ui/skeleton";

export default function Loading() {
  return (
    <div aria-busy="true" aria-label="Loading comparison" className="flex flex-col gap-6">
      <div className="flex flex-col gap-2 pt-11 pb-2 lg:pt-8">
        <Skeleton className="h-7 w-56" />
        <Skeleton className="h-4 w-96 max-w-full" />
      </div>
      <Skeleton className="h-20 rounded-lg" />
      <div className="card-base flex flex-col gap-5 p-6">
        <Skeleton className="h-9 w-72 max-w-full" />
        <Skeleton className="h-3 w-full rounded-pill" />
        <div className="grid grid-cols-3 gap-4 lg:grid-cols-6">
          {[0, 1, 2, 3, 4, 5].map((i) => (
            <Skeleton key={i} className="h-12" />
          ))}
        </div>
      </div>
      <Skeleton className="h-10 w-80 max-w-full rounded-pill" />
      <Skeleton className="h-64 rounded-lg" />
    </div>
  );
}
