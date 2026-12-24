import {
  SidebarActions,
  ListItem,
  IconButton,
  SearchInput,
} from "@tariboy/design-system";
import { Search, CirclePlus } from "lucide-react";
import { useState } from "react";
import { example } from "../examples";
export default {
  title: "Components/SidebarActions",
  component: SidebarActions,
  decorators: [example],
};
export function NewThread() {
  const [active, set] = useState(false);
  return (
    <aside>
      <SidebarActions>
        <ListItem onClick={() => set(false)}>
          <CirclePlus />
          New thread
        </ListItem>
        <IconButton
          icon={Search}
          label="Search threads"
          active={active}
          onClick={() => set(!active)}
        />
      </SidebarActions>
      {active && (
        <SearchInput
          autoFocus
          aria-label="Search threads"
          placeholder="Search threads"
        />
      )}
    </aside>
  );
}
