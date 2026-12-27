package httpapi

import (
	"errors"
	"io"
	"net/http"

	"interstellar-trade-platform/backend/internal/domain"
	"interstellar-trade-platform/backend/internal/service"
)

// decodeSignRequest reads the body of a request that may carry a signature made
// on the user's device. Clients that let the server sign send no body.
func decodeSignRequest(r *http.Request) (req service.SignRequest, err error) {
	if err = decodeJSON(r, &req); err != nil && !errors.Is(err, io.EOF) {
		return req, domain.BadRequest(err.Error())
	}
	return req, nil
}

func (a *API) writeDraft(w http.ResponseWriter, v service.DraftText, err error) {
	if err != nil {
		a.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (a *API) handleDraftOffer(w http.ResponseWriter, r *http.Request) {
	var req service.CreateOfferRequest
	if err := decodeJSON(r, &req); err != nil {
		a.writeError(w, domain.BadRequest(err.Error()))
		return
	}
	v, err := a.service.DraftOffer(a.token(r), req)
	a.writeDraft(w, v, err)
}

func (a *API) handleDraftAcceptance(w http.ResponseWriter, r *http.Request) {
	v, err := a.service.DraftAcceptance(a.token(r), r.PathValue("id"))
	a.writeDraft(w, v, err)
}

func (a *API) handleDraftCancel(w http.ResponseWriter, r *http.Request) {
	v, err := a.service.DraftCancel(a.token(r), r.PathValue("id"), r.URL.Query().Get("colony_id"))
	a.writeDraft(w, v, err)
}

func (a *API) handleListDevices(w http.ResponseWriter, r *http.Request) {
	v, err := a.service.ListDevices(a.token(r))
	if err != nil {
		a.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (a *API) handleRegisterDevice(w http.ResponseWriter, r *http.Request) {
	var req service.RegisterDeviceRequest
	if err := decodeJSON(r, &req); err != nil {
		a.writeError(w, domain.BadRequest(err.Error()))
		return
	}
	v, err := a.service.RegisterDevice(a.token(r), req)
	if err != nil {
		a.audit(r, "device.registered", "failure")
		a.writeError(w, err)
		return
	}
	a.audit(r, "device.registered", "success", "device_id", v.ID, "public_key", v.PublicKey)
	writeJSON(w, http.StatusCreated, v)
}

func (a *API) handleRevokeDevice(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	v, err := a.service.RevokeDevice(a.token(r), id)
	if err != nil {
		a.audit(r, "device.revoked", "failure", "device_id", id)
		a.writeError(w, err)
		return
	}
	a.audit(r, "device.revoked", "success", "device_id", id)
	writeJSON(w, http.StatusOK, v)
}
