import { MarkdownReply } from "@tariboy/design-system";
import { example } from "../examples";
export default {
  title: "Components/MarkdownReply",
  component: MarkdownReply,
  decorators: [example],
  args: { children: "Tests **passed** in `next/core`." },
};
export const InlineCode = {};
export const CodeBlock = {
  args: { children: "~~~sh\ntariboy image build . --name basic\n~~~" },
};
export const Table = {
  args: {
    children: "|Field|Before|After|\n|---|---|---|\n|Timeout|120 s|120 s|",
  },
};
export const List = {
  args: {
    children:
      "1. Review the failing test\n2. Reproduce the timeout\n3. Fix the regression",
  },
};
