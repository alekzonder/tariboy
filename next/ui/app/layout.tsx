import "@fontsource-variable/golos-text";
import "@fontsource-variable/jetbrains-mono";
import "./styles.css";
export const metadata = { title: "Tariboy" };
export default function Layout({ children }: { children: React.ReactNode }) {
  return (
    <html lang="en">
      <body>{children}</body>
    </html>
  );
}
