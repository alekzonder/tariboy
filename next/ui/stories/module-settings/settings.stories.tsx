import { Example } from "../daemon/example";

export default {
  title: "Settings/Module settings",
  parameters: { layout: "fullscreen" },
};

export const Library = () => (
  <Example screen="core.moduleSettings" daemon={{ modules: true }} />
);
export const Search = () => (
  <Example
    screen="core.moduleSettings"
    daemon={{ modules: true, query: "library" }}
  />
);
export const AllSettings = () => (
  <Example
    screen="core.moduleSettings"
    daemon={{ modules: true, query: "library", all: true }}
  />
);
export const Tracing = () => (
  <Example
    screen="core.configuration"
    daemon={{ modules: true, query: "tracing" }}
  />
);
export const General = () => (
  <Example screen="core.configuration" daemon={{ modules: true }} />
);
