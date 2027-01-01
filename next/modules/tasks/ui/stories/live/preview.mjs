// Run from next/ after building Storybook. No access to Workbench or daemon data.
import { preview } from "vite";
import { WebSocketServer } from "ws";

const server = await preview({
  root: "ui",
  configFile: false,
  build: { outDir: process.env.LIVE_STORYBOOK_DIR || "storybook-static" },
  preview: { host: "127.0.0.1", port: 6017, strictPort: true, cors: false },
});
const sockets = new WebSocketServer({
  server: server.httpServer,
  path: "/demo-events",
  maxPayload: 64,
  verifyClient: ({ origin }) => origin === "http://127.0.0.1:6017",
});
sockets.on("connection", (peer) => {
  // One independent demo per story. The source continues while delivery is paused.
  let revision = 1;
  let paused = false;
  function snapshot() {
    if (!paused) peer.send(String(revision));
  }
  snapshot();
  let actor;
  peer.on("close", () => clearInterval(actor));
  peer.on("message", (data) => {
    clearInterval(actor);
    switch (String(data)) {
      case "play":
        if (!paused && revision < 4)
          actor = setInterval(() => {
            revision++;
            snapshot();
            if (revision === 4) clearInterval(actor);
          }, 3500);
        return;
      case "stop":
        return;
      case "next":
        revision = Math.min(4, revision + 1);
        break;
      case "pause":
        paused = true;
        break;
      case "resume":
        paused = false;
        break;
      case "restart":
        revision = 0;
        paused = false;
        break;
      default:
        return;
    }
    snapshot();
  });
});
console.log("Tasks demo · http://127.0.0.1:6017");
