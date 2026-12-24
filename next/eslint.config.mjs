import js from "@eslint/js";
import { defineConfig, globalIgnores } from "eslint/config";
import ts from "typescript-eslint";

export default defineConfig(
  globalIgnores([
    "**/.next/",
    "**/dist/",
    "**/out/",
    "**/storybook-static/",
    "**/next-env.d.ts",
  ]),
  {
    files: [
      "ui/**/*.{ts,tsx}",
      "libs/*/**/*.{ts,tsx}",
      "modules/*/ui/**/*.{ts,tsx}",
    ],
    extends: [js.configs.recommended, ts.configs.recommended],
  },
);
