import { Skeleton } from "@tariboy/design-system";
import { example } from "../examples";
export default {
  title: "Components/Skeleton",
  component: Skeleton,
  decorators: [example],
};
export const Default = { args: { label: "Loading threads…", rows: 3 } };
