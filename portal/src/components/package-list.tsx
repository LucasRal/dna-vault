"use client";

import { useQuery } from "@tanstack/react-query";
import Link from "next/link";

import { StatusBadge } from "@/components/status-badge";
import { isInProgress, listPackages } from "@/lib/packages";

export function PackageList() {
  const packages = useQuery({
    queryKey: ["packages"],
    queryFn: () => listPackages(),
    // A function: TanStack Query calls it after each answer to decide when
    // to ask again. Every 2 seconds while any package has a step in
    // progress; otherwise not at all (an upload refreshes the list itself).
    refetchInterval: (query) => (query.state.data?.some(isInProgress) ? 2000 : false),
  });

  if (packages.isPending) return <p className="text-sm text-muted-foreground">Loading…</p>;
  if (packages.isError) return <p className="text-sm text-destructive">{packages.error.message}</p>;
  if (packages.data.length === 0) {
    return <p className="text-sm text-muted-foreground">Nothing stored yet. Your packages will be listed here.</p>;
  }

  return (
    <ul className="divide-y rounded-lg border bg-card" data-testid="package-list">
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
  );
}
