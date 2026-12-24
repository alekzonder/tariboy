import type { ReactNode } from "react";
export function Catalog({
  title,
  description,
  children,
}: {
  title: string;
  description?: string;
  children: ReactNode;
}) {
  return (
    <div className="catalog">
      <div className="examples">
        <h1>{title}</h1>
        {description && <p>{description}</p>}
        {children}
      </div>
    </div>
  );
}
