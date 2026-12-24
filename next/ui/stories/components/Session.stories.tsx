import { Session, EmptyState } from "@tariboy/design-system";
import { example } from "../examples";
export default {
  title: "Patterns/Session",
  component: Session,
  decorators: [example],
};
export const Thread = () => (
  <Session empty>
    <EmptyState title="What would you like to work on?" />
  </Session>
);
export const Agent = () => (
  <Session agent>
    <EmptyState title="Ready for the first iteration">
      Enter instructions below or run the agent with its saved settings.
    </EmptyState>
  </Session>
);
