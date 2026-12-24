import "@fontsource-variable/golos-text";
import "@fontsource-variable/jetbrains-mono";
import "../../design-system/styles.css";
export const metadata = { title: "Tariboy", icons: { icon: "/icon.svg" } };
export default function Layout({ children }: { children: React.ReactNode }) {
  return (
    <html lang="en">
      <body className="tariboy">{children}</body>
    </html>
  );
}
