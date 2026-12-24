import { TimelineEvent } from "@tariboy/design-system";
import {
  Mail,
  Square,
  Play,
  RefreshCw,
  Check,
  Clock3,
  TriangleAlert,
} from "lucide-react";
import { example } from "../examples";
export default {
  title: "Components/TimelineEvent",
  component: TimelineEvent,
  decorators: [example],
};
export const MailTrigger = () => (
  <TimelineEvent>
    <Mail />
    Mail from reviewer<time>10:34</time>
  </TimelineEvent>
);
export const Manual = () => (
  <TimelineEvent>
    <Play />
    Manual<time>10:34</time>
  </TimelineEvent>
);
export const Interval = () => (
  <TimelineEvent>
    <Clock3 />
    Interval · 30 min<time>10:30</time>
  </TimelineEvent>
);
export const Running = () => (
  <TimelineEvent status busy>
    <RefreshCw />
    Reviewing instructions…
  </TimelineEvent>
);
export const Completed = () => (
  <TimelineEvent status>
    <Check />
    Iteration completed · 2m 14s
  </TimelineEvent>
);
export const Failed = () => (
  <TimelineEvent status>
    <TriangleAlert />
    Iteration failed · 8s
  </TimelineEvent>
);
export const Stopped = () => (
  <TimelineEvent status>
    <Square />
    Iteration stopped · By operator
  </TimelineEvent>
);
