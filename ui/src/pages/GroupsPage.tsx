import { useCallback, useEffect, useRef, useState } from "react";
import type { GroupRow, GroupView } from "@/types";
import { errorText } from "@/lib/errors";
import { useApi } from "@/components/apiContext";
import { GroupWizard } from "@/components/GroupWizard";
import { Button } from "@/components/ui/button";
import { useSearchParams } from "react-router-dom";
import { GroupCreateCard } from "./groups/GroupCreateCard";
import { GroupList } from "./groups/GroupList";
import { GroupDetailCard } from "./groups/GroupDetailCard";
import { TeamImportCard } from "./groups/TeamImportCard";
import { useTeamImport } from "./groups/useTeamImport";

export default function GroupsPage() {
  const [searchParams] = useSearchParams();
  const api = useApi();
  const [groupError, setGroupError] = useState("");
  const [groups, setGroups] = useState<GroupRow[]>([]);
  const [inspectError, setInspectError] = useState<{ name: string; message: string }>();
  const [sel, setSel] = useState<GroupView | null>(null);
  const [newName, setNewName] = useState("");
  const [newLead, setNewLead] = useState("");
  const [assignAgent, setAssignAgent] = useState("");
  const [wizard, setWizard] = useState(false);
  const [rename, setRename] = useState("");

  const listRequest = useRef(0);
  const inspectRequest = useRef(0);
  const load = useCallback(() => {
    const request = ++listRequest.current;
    return api.groups
      .listGroups()
      .then((r) => {
        if (request !== listRequest.current) return;
        setGroupError("");
        setGroups(r.groups);
      })
      .catch((error) => {
        if (request === listRequest.current) setGroupError(errorText(error));
      });
  }, [api]);
  const inspect = useCallback(
    (name: string) => {
      const request = ++inspectRequest.current;
      return api.groups
        .getTeam(name)
        .then((group) => {
          if (request !== inspectRequest.current) return;
          setInspectError(undefined);
          setSel(group);
          setRename(group.name);
        })
        .catch((error) => {
          if (request !== inspectRequest.current) return;
          setSel(null);
          setInspectError({ name, message: errorText(error) });
        });
    },
    [api],
  );
  const refreshSelected = (team = sel?.name) => {
    if (team) void inspect(team);
    void load();
  };
  // The team named in the URL opens on arrival and whenever the link names another one.
  const requestedTeam = searchParams.get("team");
  useEffect(() => {
    void load();
  }, [load]);
  useEffect(() => {
    if (requestedTeam) void inspect(requestedTeam);
  }, [inspect, requestedTeam]);
  const teamImport = useTeamImport(api, load);

  return (
    <div className="space-y-4 p-6">
      <div className="flex items-center justify-between">
        <h1 className="text-lg font-semibold">Teams</h1>
        <Button
          disabled={!!groupError}
          size="sm"
          variant={wizard ? "secondary" : "default"}
          onClick={() => setWizard((w) => !w)}
        >
          {wizard ? "Close wizard" : "New team (wizard)"}
        </Button>
      </div>

      {(groupError || inspectError) && (
        <div role="alert" className="space-y-2 text-destructive">
          <p>
            {groupError
              ? `Groups unavailable: ${groupError}`
              : `Could not load team ${inspectError?.name}: ${inspectError?.message}`}
          </p>
          <Button
            variant="outline"
            onClick={() =>
              refreshSelected(inspectError?.name ?? sel?.name ?? requestedTeam ?? undefined)
            }
          >
            Retry
          </Button>
        </div>
      )}
      <fieldset disabled={!!groupError}>
        {wizard ? (
          <GroupWizard onCreated={() => void load()} />
        ) : (
          <GroupCreateCard
            api={api}
            name={newName}
            onNameChange={setNewName}
            lead={newLead}
            onLeadChange={setNewLead}
            onCreated={() => void load()}
          />
        )}
      </fieldset>
      {!groupError && (
        <div className="grid gap-4 md:grid-cols-2">
          <GroupList groups={groups} onInspect={(name) => void inspect(name)} />
          {sel && (
            <GroupDetailCard
              api={api}
              group={sel}
              rename={rename}
              onRenameChange={setRename}
              assignAgent={assignAgent}
              onAssignAgentChange={setAssignAgent}
              onClearSelection={() => setSel(null)}
              inspect={inspect}
              load={load}
              refreshSelected={() => refreshSelected()}
            />
          )}
        </div>
      )}
      <TeamImportCard teamImport={teamImport} />
    </div>
  );
}
