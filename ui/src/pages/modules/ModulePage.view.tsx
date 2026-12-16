import type { ReactNode } from "react";

export function ModulePageView({
  links,
  hostControl,
  message,
  children,
}: {
  links: ReactNode;
  hostControl: ReactNode;
  message: string | null;
  children: ReactNode;
}) {
  return (
    <section className="h-full overflow-auto p-4">
      <header className="mb-3 flex items-center justify-between gap-2">
        <h1 className="text-xl font-semibold">Modules</h1>
        {hostControl}
      </header>
      <nav aria-label="Module screens" className="flex flex-wrap gap-2">
        {links}
      </nav>
      {message && (
        <p role="status" className="p-4 text-muted-foreground">
          {message}
        </p>
      )}
      {children}
    </section>
  );
}
