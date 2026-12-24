import * as React from "react";
import * as jsxRuntime from "react/jsx-runtime";
import * as ReactDOM from "react-dom";
import * as sdk from "@tariboy/ui-sdk";
import * as design from "@tariboy/design-system";
import * as client from "@tariboy/client";

export const shared = { React, jsxRuntime, ReactDOM, sdk, design, client };
export type Shared = typeof shared;
export type ModuleFactory = { create(shared: Shared): sdk.UiModule };

export function importModule(entry: string): Promise<ModuleFactory> {
  return import(/* webpackIgnore: true */ entry);
}
