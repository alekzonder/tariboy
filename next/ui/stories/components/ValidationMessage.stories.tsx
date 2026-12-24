import { ValidationMessage, Field, TextInput } from "@tariboy/design-system";
import { fieldExample } from "../examples";
export default {
  title: "Components/ValidationMessage",
  component: ValidationMessage,
  decorators: [fieldExample],
};
export const DuplicateName = () => (
  <>
    <Field label="Name">
      <TextInput
        defaultValue="developer"
        aria-invalid
        aria-describedby="error"
      />
    </Field>
    <ValidationMessage id="error">This name is in use.</ValidationMessage>
  </>
);
export const RelativePath = () => (
  <>
    <Field label="Directory" stacked>
      <TextInput defaultValue="src/" aria-invalid aria-describedby="error" />
    </Field>
    <ValidationMessage id="error">Enter an absolute path.</ValidationMessage>
  </>
);
