import { defineModule } from "@tariboy/ui-sdk";
import { AgentGoal } from "./agent-goal";
import { TasksLink, TasksScreen } from "./screen";

export default defineModule({
  id: "tasks",
  activate({ screens, slots }) {
    screens.register({
      id: "queue",
      title: "Tasks",
      path: "tasks",
      scope: "server",
      component: TasksScreen,
    });
    slots.register("sidebar.links", { id: "link", component: TasksLink });
    slots.register("agent.settings.sections", {
      id: "goal",
      component: AgentGoal,
    });
  },
});
