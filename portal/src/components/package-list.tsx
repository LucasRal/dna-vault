"use client";

import { useQuery, type UseQueryResult } from "@tanstack/react-query";
import Link from "next/link";

import { ScrollRegion } from "@/components/scroll-region";
import { StatusBadge } from "@/components/status-badge";
import { isInProgress, listPackages, type Package } from "@/lib/packages";

export function PackageList() {
  const packages = useQuery({
    queryKey: ["packages"],
    queryFn: () => listPackages(),
    // A function: TanStack Query calls it after each answer to decide when
    // to ask again. Every 2 seconds while any package has a step in
    // progress; otherwise not at all (an upload refreshes the list itself).
    refetchInterval: (query) => (query.state.data?.some(isInProgress) ? 2000 : false),
  });

  return (
    <section className="space-y-3">
      {/* The count is next to the title: the list shows about four files
          and scrolls for the rest, so the title says how many there are. */}
      <h2 className="text-base font-medium">Your files{packages.data ? ` (${packages.data.length})` : ""}</h2>
      <Body packages={packages} />
    </section>
  );
}

function Body({ packages }: { packages: UseQueryResult<Package[]> }) {
  if (packages.isPending) return <p className="text-sm text-muted-foreground">Loading…</p>;
  if (packages.isError) return <p className="text-sm text-destructive">{packages.error.message}</p>;
  if (packages.data.length === 0) {
    return <p className="text-sm text-muted-foreground">Nothing stored yet. Your files will be listed here.</p>;
  }

  return (
    <ScrollRegion label="Your files" limit="roomy:max-h-[15.5rem]" className="border bg-card">
    <ul className="divide-y" data-testid="package-list">
      {packages.data.map((pkg) => (
        <li key={pkg.id}>
          <Link href={`/packages/${pkg.id}`} className="flex items-center gap-3 px-4 py-3 hover:bg-secondary/60">
            <span className="min-w-0 flex-1">
              <span className="block truncate font-medium">{pkg.file_name}</span>
              <span className="block text-xs text-muted-foreground">
                {new Date(pkg.created_at).toLocaleString("en-GB")} · {pkg.size_bytes.toLocaleString("en-US")} bytes
              </span>
            </span>
            <StatusBadge status={pkg.status} />
          </Link>
        </li>
      ))}
    </ul>
    </ScrollRegion>
  );
}
