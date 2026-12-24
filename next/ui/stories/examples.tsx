import type { Decorator } from "@storybook/react-vite";
import { Field } from "@tariboy/design-system";
import { Catalog } from "./catalog";

export const example: Decorator = (Story, context) => (
  <Catalog
    title={context.title.split("/").at(-1)!}
    description={context.parameters.description}
  >
    <div className="samples">
      <Story />
    </div>
  </Catalog>
);
export const fieldExample: Decorator = (Story, context) => (
  <Catalog
    title={context.title.split("/").at(-1)!}
    description={context.parameters.description}
  >
    <div
      className={
        context.title.endsWith("/Disclosure") ? "fields" : "example-field"
      }
    >
      {context.parameters.field ? (
        <Field label={context.parameters.field}>
          <Story />
        </Field>
      ) : (
        <Story />
      )}
    </div>
  </Catalog>
);
