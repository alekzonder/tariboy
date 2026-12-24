import "@fontsource-variable/golos-text";
import "@fontsource-variable/jetbrains-mono";
import "@tariboy/design-system/styles.css";
import { createRoot } from "react-dom/client";
import { Playground } from "./controls";

createRoot(document.getElementById("playground")!).render(<Playground />);
