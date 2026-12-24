import { Failure, Toast, Button } from "@tariboy/design-system";
import { TriangleAlert } from "lucide-react";
import { useState } from "react";
import { example } from "../examples";
export default {
  title: "Components/Failure",
  component: Failure,
  decorators: [example],
};
export const Error = () => (
  <Failure>
    <TriangleAlert />
    The repository is read-only.
  </Failure>
);
export function WithAction() {
  const [reset, set] = useState(false);
  return reset ? (
    <Toast>Session reset</Toast>
  ) : (
    <Failure>
      The previous session was lost.
      <Button variant="outlined" onClick={() => set(true)}>
        Reset session
      </Button>
    </Failure>
  );
}
