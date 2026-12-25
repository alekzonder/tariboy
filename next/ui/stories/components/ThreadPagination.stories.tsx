import { useState } from "react";
import { ThreadPagination } from "@tariboy/design-system";
import { example } from "../examples";
export default {
  title: "Components/ThreadPagination",
  component: ThreadPagination,
  decorators: [example],
};
export function FivePages() {
  const [page, set] = useState(0);
  return (
    <ThreadPagination
      page={page}
      count={5}
      change={(step) => set(page + step)}
    />
  );
}
