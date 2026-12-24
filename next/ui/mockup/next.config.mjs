import { resolve } from "node:path";

export default {
  devIndicators: false,
  outputFileTracingRoot: resolve(import.meta.dirname, "../.."),
};
