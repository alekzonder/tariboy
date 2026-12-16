import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import type { CreateAgentForm } from "./useCreateAgentForm";

export function CapabilityFields({
  draft,
  updateDraft,
  formDisabled,
  displayedCapabilities,
  schemaV2,
  capabilityDraft,
  setCapabilityDraft,
  addCapability,
}: Pick<
  CreateAgentForm,
  | "draft"
  | "updateDraft"
  | "formDisabled"
  | "displayedCapabilities"
  | "schemaV2"
  | "capabilityDraft"
  | "setCapabilityDraft"
  | "addCapability"
>) {
  return (
    <div className="space-y-2">
      <Label>capabilities</Label>
      <div className="flex flex-wrap gap-1">
        {displayedCapabilities.length === 0 && (
          <span className="text-xs text-muted-foreground">none</span>
        )}
        {displayedCapabilities.map((capability) => (
          <Badge key={capability} variant="secondary" className="gap-1">
            {capability}
            {!schemaV2 && (
              <button
                type="button"
                aria-label={`remove ${capability}`}
                onClick={() =>
                  updateDraft(
                    "capabilities",
                    draft.capabilities.filter((value) => value !== capability),
                  )
                }
              >
                ×
              </button>
            )}
          </Badge>
        ))}
      </div>
      {schemaV2 ? (
        <p className="text-xs text-muted-foreground">
          Capabilities are owned by this schema-v2 image.
        </p>
      ) : (
        <div className="flex gap-2">
          <Input
            aria-label="capability name"
            value={capabilityDraft}
            onChange={(event) => setCapabilityDraft(event.target.value)}
            onKeyDown={(event) => {
              if (event.key === "Enter") {
                event.preventDefault();
                addCapability();
              }
            }}
            disabled={formDisabled}
            className="h-8"
          />
          <Button
            type="button"
            size="sm"
            variant="outline"
            onClick={addCapability}
            disabled={formDisabled}
          >
            Add capability
          </Button>
        </div>
      )}
    </div>
  );
}
