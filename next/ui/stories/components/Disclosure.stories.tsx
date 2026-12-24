import { Disclosure, Field, TextInput } from "@tariboy/design-system";
import { fieldExample } from "../examples";
export default {
  title: "Components/Disclosure",
  component: Disclosure,
  decorators: [fieldExample],
};
export const Expanded = () => (
  <Disclosure title="Basics" open>
    <Field label="Name">
      <TextInput defaultValue="developer" />
    </Field>
  </Disclosure>
);
export const Collapsed = () => (
  <Disclosure title="Access">
    <Field label="Capabilities">
      <TextInput defaultValue="mail" />
    </Field>
  </Disclosure>
);
