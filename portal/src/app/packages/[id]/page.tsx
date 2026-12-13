import { Suspense } from "react";

import { PackageDetail } from "@/components/package-detail";
import { SiteHeader } from "@/components/site-header";

// The detail page of one package. Everything on it changes every few
// seconds, so it is all fetched in the browser (PackageDetail is a client
// component). The Suspense boundary is there because PackageDetail reads the
// id from the URL with useParams, which is not known when the page's shell
// is prerendered.
export default function PackagePage() {
  return (
    <div className="flex flex-1 flex-col">
      <SiteHeader />
      <main className="mx-auto w-full max-w-5xl flex-1 px-6 py-5">
        <Suspense fallback={<p className="text-muted-foreground">Loading…</p>}>
          <PackageDetail />
        </Suspense>
      </main>
    </div>
  );
}
