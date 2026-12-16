package bundled

import (
	"net/http"

	"github.com/alekzonder/tariboy/internal/storeproto"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// StoreProvider supplies both catalog services and leased sources.
const StoreProvider = "stores"

type ServicePolicy struct {
	WorkerDeadline bool
	Mutation       bool
}

// PrivateService only extends the deadline for setup work. Status reads
// use the same service with Setup false and keep the normal timeout.
func PrivateService(module, name string, in any) ServicePolicy {
	if module == StoreProvider {
		switch name {
		case storeproto.CatalogReadService:
			req, _ := in.(storeproto.CatalogReadRequest)
			return ServicePolicy{WorkerDeadline: req.Setup}
		case storeproto.CatalogAddService:
			return ServicePolicy{WorkerDeadline: true, Mutation: true}
		}
	}
	return ServicePolicy{}
}

// WaitForAgent applies only after the host reserves a verified tool socket.
func WaitForAgent(module, method string, route modproto.AgentRoute) bool {
	return module == StoreProvider && method == http.MethodPost && route.Method == method &&
		route.Path == "/tools/image/build" && route.Capability == "image-creator"
}
