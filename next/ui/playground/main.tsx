import "@fontsource-variable/golos-text";
import "@fontsource-variable/jetbrains-mono";
import "@tariboy/design-system/styles.css";
import { createRoot } from "react-dom/client";
import { Playground } from "./controls";

const initial =
  new URLSearchParams(location.search).get("scenario") ?? "multiple-servers";
createRoot(document.getElementById("playground")!).render(
  <Playground initial={initial} />,
);
