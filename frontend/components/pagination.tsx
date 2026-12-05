import Link from "next/link";
import { ChevronRight, ChevronsLeft } from "lucide-react";
import { Button } from "@nayanjaiswal1/kit/ui/button";

/** Cursor pagination: forward with the API's next_cursor, back to the first page. basePath may carry a query. */
export function Pagination({ basePath, cursor, next }: { basePath: string; cursor?: string; next: string }) {
  if (!cursor && !next) return null;
  return (
    <nav aria-label="Pagination" className="mt-4 flex justify-between gap-2">
      {cursor ? (
        <Button asChild variant="outline" size="sm">
          <Link href={basePath} className="hover:no-underline">
            <ChevronsLeft aria-hidden />
            First page
          </Link>
        </Button>
      ) : (
        <span />
      )}
      {next ? (
        <Button asChild variant="outline" size="sm">
          <Link href={`${basePath}${basePath.includes("?") ? "&" : "?"}cursor=${encodeURIComponent(next)}`} className="hover:no-underline">
            Next page
            <ChevronRight aria-hidden />
          </Link>
        </Button>
      ) : null}
    </nav>
  );
}
