import type { UserConfig } from "vite";

const globals = {
  react: "React",
  "react/jsx-runtime": "jsxRuntime",
  "react-dom": "ReactDOM",
  "@tariboy/ui-sdk": "sdk",
  "@tariboy/design-system": "design",
  "@tariboy/client": "client",
};

export function defineModuleBuild(): UserConfig {
  return {
    oxc: { jsx: { runtime: "automatic", development: false } },
    build: {
      lib: {
        entry: "src/index.tsx",
        name: "uiModule",
        formats: ["iife"],
        fileName: () => "index.js",
        cssFileName: "styles",
      },
      rolldownOptions: {
        external: Object.keys(globals),
        output: {
          exports: "default",
          minify: false,
          globals,
          // Bind the IIFE's externals lexically, without installing browser globals.
          banner: `export function create({ ${Object.values(globals).join(", ")} }) {`,
          footer: "return uiModule;\n}",
        },
      },
    },
  };
}
