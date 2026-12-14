import Link from "next/link";

import { UserMenu } from "@/components/user-menu";

export function SiteHeader() {
  return (
    <header className="border-b bg-card">
      <div className="mx-auto flex w-full max-w-5xl items-center gap-3 px-6 py-4">
        <Link href="/" className="flex items-center gap-3">
          {/* eslint-disable-next-line @next/next/no-img-element -- a 400-byte inline mark; nothing to optimise */}
          <img src="/icon.svg" alt="" className="size-7" />
          <span className="text-base font-semibold tracking-tight">DNA vault</span>
        </Link>
        <div className="ml-auto">
          <UserMenu />
        </div>
      </div>
    </header>
  );
}
