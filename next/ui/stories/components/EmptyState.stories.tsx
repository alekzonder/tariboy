import { EmptyState } from "@tariboy/design-system";
import { example } from "../examples";
export default {
  title: "Components/EmptyState",
  component: EmptyState,
  decorators: [example],
};
export const NewThread = () => (
  <EmptyState title="What would you like to work on?" />
);
export const FirstIteration = () => (
  <EmptyState title="Ready for the first iteration">
    Enter instructions below or run the agent with its saved settings.
  </EmptyState>
);
