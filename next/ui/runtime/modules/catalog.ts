import { compatible } from "@tariboy/client";
import sdk from "../../../libs/ui-sdk/package.json";
import type { ConnectionState } from "@tariboy/ui-sdk";

type Versions = Record<string, string>;
export type Requirements = { required: Versions; optional: Versions };
export type Manifest = {
  id: string;
  version: string;
  sdk: string;
  digest: string;
  entry: string;
  styles?: string[];
  apis: Requirements;
};

function validId(id: string) {
  return (
    typeof id === "string" &&
    /^[a-z][a-z0-9_-]{0,62}$/.test(id) &&
    !["rpc", "daemon"].includes(id)
  );
}

function versions(value: Versions) {
  return (
    value &&
    typeof value === "object" &&
    !Array.isArray(value) &&
    Object.entries(value).every(([api, v]) => validId(api) && compatible(v, v))
  );
}

export function validate(item: Manifest) {
  const invalid = "Invalid UI module declaration.";
  if (
    !item ||
    !validId(item.id) ||
    item.id === "core" ||
    item.id === "ui" ||
    typeof item.version !== "string" ||
    !/^[a-zA-Z0-9][a-zA-Z0-9_.+-]{0,126}$/.test(item.version) ||
    typeof item.digest !== "string" ||
    !/^[a-f0-9]{64}$/.test(item.digest) ||
    !versions(item.apis?.required) ||
    !versions(item.apis?.optional)
  )
    return invalid;
  const prefix = "/ui/modules/" + item.id + "/" + item.digest + "/";
  function asset(path: string, extension: string) {
    return (
      typeof path === "string" &&
      path.startsWith(prefix) &&
      path.endsWith(extension) &&
      path
        .slice(prefix.length)
        .split("/")
        .every(
          (part) => /^[\w.-]+$/.test(part) && part !== "." && part !== "..",
        )
    );
  }
  if (
    !asset(item.entry, ".js") ||
    (item.styles !== undefined &&
      (!Array.isArray(item.styles) ||
        !item.styles.every((path) => asset(path, ".css"))))
  )
    return invalid;
  if (typeof item.sdk !== "string" || !compatible(sdk.version, item.sdk))
    return "Incompatible UI SDK for " + item.id + ".";
}

export function accepts(
  apis: Requirements,
  state?: ConnectionState,
  cached = false,
) {
  return Object.entries(apis.required).every(
    ([api, v]) =>
      (state?.status === "connected" || (cached && !!state?.profileId)) &&
      compatible(state.apis[api], v),
  );
}

export function restrict(
  apis: Requirements,
  state: ConnectionState,
): ConnectionState {
  const visible = { ...state.apis };
  for (const [api, v] of Object.entries(apis.optional))
    if (!compatible(visible[api], v)) delete visible[api];
  return { ...state, apis: visible };
}
