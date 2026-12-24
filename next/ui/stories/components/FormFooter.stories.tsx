import { Button, FormFooter } from "@tariboy/design-system";
import { example } from "../examples";
export default {
  title: "Components/FormFooter",
  component: FormFooter,
  decorators: [example],
};
export const Edit = () => (
  <FormFooter>
    <Button variant="outlined">Cancel</Button>
    <Button variant="action">Save changes</Button>
  </FormFooter>
);
export const Invalid = () => (
  <FormFooter>
    <Button variant="outlined">Cancel</Button>
    <Button variant="action" disabled>
      Create agent
    </Button>
  </FormFooter>
);
