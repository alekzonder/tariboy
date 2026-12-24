import { useState } from "react";
import { JumpToLatest } from "@tariboy/design-system";
import { example } from "../examples";
export default {
  title: "Components/JumpToLatest",
  component: JumpToLatest,
  decorators: [example],
};
export function NewActivity() {
  const [seen, set] = useState(false);
  return (
    <div style={{ position: "relative", height: 80, width: "100%" }}>
      {seen ? (
        <p role="status">Up to date</p>
      ) : (
        <JumpToLatest onClick={() => set(true)} />
      )}
    </div>
  );
}
