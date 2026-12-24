import { IterationBar, ListItem, Toast } from "@tariboy/design-system";
import { useState } from "react";
import { useRef } from "react";
import { example } from "../examples";
export default {
  title: "Patterns/IterationBar",
  component: IterationBar,
  decorators: [example],
};
export function Running() {
  const [choice, choose] = useState("");
  const menu = useRef<HTMLDivElement>(null);
  return (
    <>
      <IterationBar
        number={42}
        status="Running"
        automatic="Mail · Every 30 min"
        menu={menu}
        history={() => choose("Iterations")}
        rules={() => choose("Automatic runs")}
        settings={() => choose("Settings")}
      >
        {[
          "Cancel iteration",
          "Process status",
          "Send instructions",
          "View logs",
          "Iteration details",
        ].map((label) => (
          <ListItem
            key={label}
            onClick={() => {
              menu.current?.hidePopover();
              choose(label);
            }}
          >
            {label}
          </ListItem>
        ))}
      </IterationBar>
      {choice && <Toast>{choice}</Toast>}
    </>
  );
}
