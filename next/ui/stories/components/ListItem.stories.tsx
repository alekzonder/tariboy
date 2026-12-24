import {
  ListItem,
  Sidebar,
  SearchInput,
  Disclosure,
  HarnessMark,
  Activity,
} from "@tariboy/design-system";
import { Bot, Box } from "lucide-react";
import { useState } from "react";
import { Catalog } from "../catalog";
export default { title: "Components/ListItem", component: ListItem };
export function Navigation() {
  const [current, select] = useState("developer");
  const [search, query] = useState("");
  const items = [
    "Workspace overview",
    "Thread permissions",
    "This long conversation title should truncate without hiding the icon",
  ];
  return (
    <Catalog
      title="Navigation"
      description="Search, select an item or collapse a group."
    >
      <Sidebar>
        <SearchInput
          placeholder="Search threads"
          aria-label="Search threads"
          value={search}
          onChange={(e) => query(e.target.value)}
        />
        <Disclosure title="Threads" open>
          {items.map(
            (name, i) =>
              name.toLowerCase().includes(search.toLowerCase()) && (
                <ListItem
                  key={name}
                  title={name}
                  active={current === name}
                  onClick={() => select(name)}
                >
                  <HarnessMark name={["Codex", "Claude Code", "OpenCode"][i]} />
                  <span>{name}</span>
                </ListItem>
              ),
          )}
        </Disclosure>
        <Disclosure title="Agents" open>
          <ListItem
            active={current === "developer"}
            onClick={() => select("developer")}
          >
            <Bot />
            developer
            <Activity state="Working" />
          </ListItem>
        </Disclosure>
        <Disclosure title="Agent images">
          <ListItem
            onClick={() => select("basic")}
            active={current === "basic"}
          >
            <Box />
            basic
          </ListItem>
        </Disclosure>
      </Sidebar>
    </Catalog>
  );
}
