import { preview } from "vite";

const server = await preview({
  configFile: false,
  appType: "mpa",
  build: { outDir: "out" },
  preview: { host: "127.0.0.1", port: 0 },
  plugins: [
    {
      name: "workspace-routes",
      configurePreviewServer({ middlewares }) {
        middlewares.use((request, _response, next) => {
          if (request.url.startsWith("/w/")) request.url = "/index.html";
          next();
        });
      },
    },
  ],
});
console.log("Threads preview", new URL(server.resolvedUrls.local[0]).origin);
