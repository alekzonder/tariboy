package moduleapi

import (
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/mail"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// maxAddresses bounds the set of PUT mail/addresses.
const maxAddresses = 10000

// maxAddressesBody bounds the body of PUT mail/addresses: room for
// maxAddresses addresses of a long scheme.
const maxAddressesBody = 4 << 20

// Addresses is the slice of the mail service the address routes need.
type Addresses interface {
	SetAddressesGuarded(module string, addresses []string, admit func() error) (int, error)
	AddAddressGuarded(module, address string, admit func() error) error
	RemoveAddressGuarded(module, address string, admit func() error) error
	AddressCount(module string) (int, error)
	Position() (int64, error)
}

// putAddresses is PUT mail/addresses: the set replaces the module's addresses.
func (a *API) putAddresses(w http.ResponseWriter, r *http.Request, id modulehost.Identity) {
	if a.cfg.Addresses == nil {
		unavailable(w, "mail")
		return
	}
	var body modproto.MailAddressesRequest
	if !decodeWholeBody(w, r, maxAddressesBody, &body) {
		return
	}
	if len(body.Addresses) > maxAddresses {
		api.WriteErr(w, http.StatusBadRequest, "invalid_argument", "at most "+strconv.Itoa(maxAddresses)+" addresses")
		return
	}
	for _, address := range body.Addresses {
		if !ownAddress(w, id, address) {
			return
		}
	}
	count, err := a.cfg.Addresses.SetAddressesGuarded(id.Name, body.Addresses, a.admitRegistration(r, id))
	if err != nil {
		api.WriteError(w, a.cfg.Log, "module "+id.Name+" mail addresses", err)
		return
	}
	api.WriteOK(w, modproto.MailAddressesResponse{Addresses: count})
}

func (a *API) admitRegistration(r *http.Request, id modulehost.Identity) func() error {
	return func() error {
		if _, err := a.liveIdentity(r, id); err != nil {
			return err
		}
		if a.stopping(r) {
			return api.UserError{Status: http.StatusServiceUnavailable, Code: "unavailable", Msg: "registration unavailable"}
		}
		return nil
	}
}

// postAddress is POST mail/addresses: one address is added; a repeat is a
// no-op.
func (a *API) postAddress(w http.ResponseWriter, r *http.Request, id modulehost.Identity) {
	if a.cfg.Addresses == nil {
		unavailable(w, "mail")
		return
	}
	var body modproto.MailAddressRequest
	if !api.DecodeJSONBody(w, r, maxBodyBytes, &body) {
		return
	}
	if !ownAddress(w, id, body.Address) {
		return
	}
	a.answerAddresses(w, id, a.cfg.Addresses.AddAddressGuarded(id.Name, body.Address, a.admitRegistration(r, id)))
}

// deleteAddress is DELETE mail/addresses/{address}: the address is removed
// when the module holds it; any other address changes nothing.
func (a *API) deleteAddress(w http.ResponseWriter, r *http.Request, id modulehost.Identity) {
	if a.cfg.Addresses == nil {
		unavailable(w, "mail")
		return
	}
	a.answerAddresses(w, id, a.cfg.Addresses.RemoveAddressGuarded(id.Name, r.PathValue("address"), a.admitRegistration(r, id)))
}

// getPosition is GET mail/position: the highest letter seq written.
func (a *API) getPosition(w http.ResponseWriter, _ *http.Request, id modulehost.Identity) {
	if a.cfg.Addresses == nil {
		unavailable(w, "mail")
		return
	}
	seq, err := a.cfg.Addresses.Position()
	if err != nil {
		api.WriteError(w, a.cfg.Log, "module "+id.Name+" mail position", err)
		return
	}
	api.WriteOK(w, modproto.MailPositionResponse{Seq: seq})
}

// answerAddresses answers err, or the number of addresses the module holds.
func (a *API) answerAddresses(w http.ResponseWriter, id modulehost.Identity, err error) {
	var n int
	if err == nil {
		n, err = a.cfg.Addresses.AddressCount(id.Name)
	}
	if err != nil {
		api.WriteError(w, a.cfg.Log, "module "+id.Name+" mail addresses", err)
		return
	}
	api.WriteOK(w, modproto.MailAddressesResponse{Addresses: n})
}

// ownAddress checks that address is <scheme>:<name> with a scheme of the
// module's mail.address_schemes and a valid name; a bad one is answered 400.
func ownAddress(w http.ResponseWriter, id modulehost.Identity, address string) bool {
	scheme, name, ok := strings.Cut(address, ":")
	if !ok || !slices.Contains(id.AddressSchemes, scheme) {
		api.WriteErr(w, http.StatusBadRequest, "invalid_argument",
			"address "+address+" is not of an address scheme module "+id.Name+" declares")
		return false
	}
	if !mail.ValidAddressName(name) {
		api.WriteErr(w, http.StatusBadRequest, "invalid_argument",
			"the name of address "+address+" must match "+mail.AddressNamePattern)
		return false
	}
	return true
}
