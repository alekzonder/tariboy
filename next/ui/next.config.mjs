import { resolve } from "node:path";

export default {
  devIndicators: false,
  outputFileTracingRoot: resolve(import.meta.dirname, ".."),
  ...(process.env.NODE_ENV === "development"
    ? { rewrites: () => [{ source: "/w/:path+", destination: "/" }] }
    : { output: "export" }),
};
