"use client";

import Link from "next/link";
import { usePathname } from "next/navigation";
import { Icon, type IconName } from "./icons";

// SideNav is the tenant's section nav. The current section is marked for
// assistive tech (aria-current) and visually (lime pill).
export function SideNav({ items, role }: { items: { label: string; href: string; icon: IconName; exact?: boolean }[]; role: string }) {
  const path = usePathname();
  return (
    <nav aria-label="Workspace" className="w-full shrink-0 border-b border-border p-3 md:sticky md:top-[53px] md:h-[calc(100vh-53px)] md:w-56 md:border-r md:border-b-0">
      <ul className="flex gap-1 overflow-x-auto md:flex-col md:overflow-visible">
        {items.map((it) => {
          const on = it.exact ? path === it.href : path === it.href || path.startsWith(it.href + "/");
          return (
            <li key={it.href}>
              <Link href={it.href} aria-current={on ? "page" : undefined}
                className={`flex items-center gap-3 whitespace-nowrap rounded-xl px-3 py-2 text-sm font-medium ${on ? "bg-accent text-on-accent" : "text-muted hover:bg-panel-2 hover:text-fg"}`}>
                <Icon name={it.icon} />{it.label}
              </Link>
            </li>
          );
        })}
      </ul>
      <p className="mt-6 hidden px-3 text-xs text-muted md:block">Your role: <span className="rounded-full bg-panel-2 px-2 py-0.5 font-semibold text-fg">{role}</span></p>
    </nav>
  );
}
