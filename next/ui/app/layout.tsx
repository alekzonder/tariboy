import "@fontsource-variable/golos-text";
import "@fontsource-variable/jetbrains-mono";
import "@tariboy/design-system/styles.css";
import icon from "@tariboy/design-system/icon.svg";
export const metadata = { title: "Tariboy", icons: { icon: icon.src } };
export default function Layout({ children }: { children: React.ReactNode }) {
  return (
    <html lang="en">
      <body className="tariboy">{children}</body>
    </html>
  );
}
