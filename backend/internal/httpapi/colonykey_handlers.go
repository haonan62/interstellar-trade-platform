package httpapi

import (
	"net/http"

	"interstellar-trade-platform/backend/internal/domain"
	"interstellar-trade-platform/backend/internal/service"
)

func (a *API) handleReplaceColonyKey(w http.ResponseWriter, r *http.Request) {
	var req service.ReplaceKeyRequest
	if err := decodeJSON(r, &req); err != nil {
		a.writeError(w, domain.BadRequest(err.Error()))
		return
	}
	v, err := a.service.ReplaceColonyKey(a.token(r), r.PathValue("id"), req)
	a.writeKeyChange(w, r, "colony_key.replaced", v, err)
}

func (a *API) handleRetireColonyKey(w http.ResponseWriter, r *http.Request) {
	v, err := a.service.RetireColonyKey(a.token(r), r.PathValue("id"))
	a.writeKeyChange(w, r, "colony_key.old_retired", v, err)
}

func (a *API) handleConfirmPeerKey(w http.ResponseWriter, r *http.Request) {
	var req service.ConfirmPeerKeyRequest
	if err := decodeJSON(r, &req); err != nil {
		a.writeError(w, domain.BadRequest(err.Error()))
		return
	}
	v, err := a.service.ConfirmPeerKey(a.token(r), r.PathValue("id"), req)
	a.writeKeyChange(w, r, "peer_key.confirmed", v, err)
}

func (a *API) writeKeyChange(w http.ResponseWriter, r *http.Request, event string, v domain.ColonyView, err error) {
	if err != nil {
		a.audit(r, event, "failure", "colony_id", r.PathValue("id"))
		a.writeError(w, err)
		return
	}
	a.audit(r, event, "success", "colony_id", r.PathValue("id"))
	writeJSON(w, http.StatusOK, v)
}
