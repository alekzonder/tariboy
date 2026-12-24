import { globSync, readFileSync } from "node:fs";
import { dirname, relative, resolve } from "node:path";
import ts from "typescript";

const examples =
  /^ui\/(mockup|playground|stories|\.storybook)\/|\.(stories|test|spec)\./;
const extension = /^(ui\/features\/[^/]+|modules\/[^/]+\/ui)\//;
const publicPackage =
  /^@tariboy\/(ui-sdk|conversation|design-system(?:\/(?:styles\.css|tokens\.css|icon\.svg))?|client(?:\/\w+)?|[\w-]+-client)$/;

function forbidden(file, specifier, target) {
  if (target.startsWith("../")) return true;
  if (!examples.test(file) && examples.test(target + "/")) return true;
  if (file.startsWith("libs/design-system/")) {
    return (
      /^(next|zustand|react-router(-dom)?|@tanstack\/react-query|@tariboy)(\/|$)/.test(
        specifier,
      ) ||
      (/^(ui|sdk|modules|libs)\//.test(target) &&
        !target.startsWith("libs/design-system/"))
    );
  }
  if (file.startsWith("libs/ui-sdk/")) return target.startsWith("ui/");
  const owner = file.match(extension)?.[1];
  if (!owner) return false;
  if (specifier.startsWith("@tariboy/")) {
    return (
      (target.startsWith("ui/") && !target.startsWith(owner + "/")) ||
      !publicPackage.test(specifier)
    );
  }
  return (
    /^(ui|modules|libs|sdk)\//.test(target) && !target.startsWith(owner + "/")
  );
}

export function violations(files) {
  const root = process.cwd();
  const options = new Map();
  const errors = [];
  for (const file of files) {
    const path = resolve(file);
    const config = ts.findConfigFile(
      dirname(path),
      (p) => p.startsWith(root + "/") && ts.sys.fileExists(p),
    );
    if (config && !options.has(config)) {
      const parsed = ts.getParsedCommandLineOfConfigFile(config, {}, ts.sys);
      options.set(config, parsed.options);
    }
    const source = readFileSync(path, "utf8");
    for (const { fileName: specifier } of ts.preProcessFile(source, true, true)
      .importedFiles) {
      const { resolvedModule } = ts.resolveModuleName(
        specifier,
        path,
        options.get(config) ?? {},
        ts.sys,
      );
      const target =
        resolvedModule?.resolvedFileName ?? resolve(dirname(path), specifier);
      if (forbidden(relative(root, path), specifier, relative(root, target))) {
        errors.push(file + ": forbidden import " + specifier);
      }
    }
  }
  return errors;
}

if (import.meta.main) {
  const files = globSync(
    "{ui,ui/.storybook,libs/*,modules/*/ui,sdk/typescript,modules/*/sdk/typescript}/**/*.{ts,tsx,js,mjs,mts}",
    {
      exclude: [
        "**/node_modules/**",
        "**/.next/**",
        "**/dist/**",
        "**/out/**",
        "**/storybook-static/**",
      ],
    },
  );
  const errors = violations(files);
  if (errors.length) {
    console.error(errors.join("\n"));
    process.exitCode = 1;
  }
}
