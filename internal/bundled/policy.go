package bundled

import modproto "github.com/alekzonder/tariboy/sdk/protocol"

// PrivateOwner restricts a permission to a verified provider. The provider
// must also declare the permission in its pinned manifest.
func PrivateOwner(permission string) string {
	switch permission {
	case modproto.PermAuditRedelivery:
		return "tasks"
	case modproto.PermImagesPortable, modproto.PermStoresCallbacks:
		return "stores"
	case modproto.PermComposeCallbacks:
		return "compose"
	case modproto.PermTelegramCallbacks:
		return "telegram"
	case modproto.PermSchedulerCallbacks:
		return "scheduler"
	}
	return ""
}

func ReservedName(name string) bool { return name == "scheduler" || name == "groups" }

// OwnsRegistrations identifies providers whose agent references, addresses
// and limits must survive an outage and require explicit removal.
func OwnsRegistrations(name string) bool { return name == "tasks" }

// Nightly preserves the existing top-level counts and error format.
func Nightly(name string) (categories []string, rawError bool) {
	switch name {
	case "tasks":
		return []string{"tasks", "task_idempotency"}, true
	case "assessments":
		return []string{"assessments"}, false
	}
	return nil, false
}
