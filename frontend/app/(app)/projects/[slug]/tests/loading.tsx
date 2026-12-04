import { Skeleton } from "@nayanjaiswal1/kit/ui/skeleton";

export default function Loading() {
  return (
    <div aria-busy="true" aria-label="Loading tests" className="flex flex-col gap-6">
      <div className="flex flex-col gap-2 pt-11 pb-2 lg:pt-8">
        <Skeleton className="h-7 w-40" />
        <Skeleton className="h-4 w-80 max-w-full" />
      </div>
      <div className="grid gap-4 lg:grid-cols-[minmax(0,1fr)_22rem]">
        <Skeleton className="aspect-[16/10] rounded-lg" />
        <Skeleton className="h-96 rounded-lg" />
      </div>
      <div className="grid gap-6 lg:grid-cols-[minmax(0,1fr)_20rem]">
        <div className="card-base flex flex-col gap-3 p-4">
          {[0, 1, 2, 3, 4].map((i) => (
            <Skeleton key={i} className="h-10" />
          ))}
        </div>
        <Skeleton className="h-80 rounded-lg" />
      </div>
    </div>
  );
}
