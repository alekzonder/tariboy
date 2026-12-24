import { Caption } from "@tariboy/design-system";
import { example } from "../examples";
export default {
  title: "Components/Caption",
  component: Caption,
  decorators: [example],
  args: { children: "Recent folders" },
};
export const RecentFolders = {};
export const NoResults = { args: { children: "No threads found" } };
