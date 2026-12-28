import { defineModule } from "@tariboy/ui-sdk";
import { LibraryLink, LibraryScreen } from "./screen";
import { Suggestions } from "./environment";
export default defineModule({
  id: "library",
  activate({ screens, slots }) {
    screens.register({
      id: "catalog",
      title: "Library",
      path: "library",
      scope: "server",
      component: LibraryScreen,
    });
    slots.register("sidebar.links", { id: "link", component: LibraryLink });
    slots.register("composer.suggestions", {
      id: "resources",
      component: Suggestions,
    });
  },
});
