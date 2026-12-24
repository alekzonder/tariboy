import { Info } from "@tariboy/design-system";
import { example } from "../examples";
export default {
  title: "Components/Info",
  component: Info,
  decorators: [example],
  args: {
    rows: {
      Agent: "developer",
      Image: "developer:latest",
      Directory: "/home/agent/github/tariboy/next",
    },
  },
};
export const Details = {};
export const Usage = {
  args: {
    rows: {
      "Input tokens": "12,408",
      "Output tokens": "2,134",
      "Estimated cost": "$0.08",
    },
  },
};
export const Process = {
  args: { rows: { Iteration: "#42", Status: "Running", Transport: "Session" } },
};
