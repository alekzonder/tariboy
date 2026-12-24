import { IterationItem } from "@tariboy/design-system";
import { useState } from "react";
import { Catalog } from "../catalog";
export default { title: "Components/IterationItem", component: IterationItem };
export function History() {
  const [active, select] = useState(42);
  return (
    <Catalog title="Iteration history">
      <div>
        {["Mail from reviewer", "Manual", "Interval"].map((trigger, i) => (
          <IterationItem
            key={trigger}
            number={42 - i}
            trigger={trigger}
            details={i ? "Yesterday · Completed" : "10:34 · Running"}
            active={42 - i === active}
            onClick={() => select(42 - i)}
          />
        ))}
      </div>
    </Catalog>
  );
}
