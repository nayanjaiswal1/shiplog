import { Skeleton } from "@/shared/ui/skeleton";

export default function Loading() {
  return (
    <div aria-busy="true" aria-label="Loading project" className="flex flex-col gap-6">
      <div className="flex flex-col gap-2 pt-11 pb-2 lg:pt-8">
        <Skeleton className="h-7 w-56" />
        <Skeleton className="h-4 w-24" />
      </div>
      <div className="grid gap-6 lg:grid-cols-[minmax(0,1fr)_20rem]">
        <div className="card-base flex flex-col gap-5 p-4">
          {[0, 1, 2, 3].map((i) => (
            <div key={i} className="flex items-center gap-3">
              <Skeleton className="size-6 rounded-pill" />
              <div className="flex flex-1 flex-col gap-1.5">
                <Skeleton className="h-4 w-24" />
                <Skeleton className="h-3 w-40" />
              </div>
            </div>
          ))}
        </div>
        <div className="flex flex-col gap-6">
          <Skeleton className="h-48 rounded-lg" />
          <Skeleton className="h-40 rounded-lg" />
        </div>
      </div>
    </div>
  );
}
