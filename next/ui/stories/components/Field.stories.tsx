import { Field, TextInput, Select } from "@tariboy/design-system";
import { fieldExample } from "../examples";
export default {
  title: "Components/Field",
  component: Field,
  decorators: [fieldExample],
};
export const Inline = () => (
  <Field label="Name">
    <TextInput defaultValue="developer" />
  </Field>
);
export const Stacked = () => (
  <Field stacked label="Working directory">
    <TextInput defaultValue="/home/agent/github/tariboy/next" />
  </Field>
);
export const Required = () => (
  <Field label="Agent image">
    <Select required options={["basic", "developer", "docs"]} />
  </Field>
);
