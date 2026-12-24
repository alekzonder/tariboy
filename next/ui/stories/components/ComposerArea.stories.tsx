import { ComposerArea, Button, Failure } from "@tariboy/design-system";
import { example } from "../examples";
export default {
  title: "Components/ComposerArea",
  component: ComposerArea,
  decorators: [example],
};
export const PreviousIteration = () => (
  <ComposerArea meta={<span>Session · Persistent</span>}>
    <Button variant="outlined">Go to latest iteration</Button>
  </ComposerArea>
);
export const Blocked = () => (
  <ComposerArea meta={<span>Session · Persistent</span>}>
    <Failure>The saved session uses different settings.</Failure>
  </ComposerArea>
);
