package httpapi

import (
	"net/http"

	"interstellar-trade-platform/backend/internal/domain"
	"interstellar-trade-platform/backend/internal/service"
)

func (a *API) handleListStock(w http.ResponseWriter, r *http.Request) {
	v, err := a.service.ListStock(a.token(r))
	if err != nil {
		a.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (a *API) handleDefineAsset(w http.ResponseWriter, r *http.Request) {
	var req service.AssetTypeRequest
	if err := decodeJSON(r, &req); err != nil {
		a.writeError(w, domain.BadRequest(err.Error()))
		return
	}
	v, err := a.service.DefineAsset(a.token(r), r.PathValue("id"), req)
	if err != nil {
		a.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, v)
}

func (a *API) handleChangeStock(change func(string, service.StockRequest) (service.StockOutcome, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req service.StockRequest
		if err := decodeJSON(r, &req); err != nil {
			a.writeError(w, domain.BadRequest(err.Error()))
			return
		}
		v, err := change(a.token(r), req)
		switch {
		case err != nil:
			a.writeError(w, err)
		case v.Pending != nil: // dual control: a second admin must approve
			writeJSON(w, http.StatusAccepted, v.Pending)
		default:
			writeJSON(w, http.StatusOK, v.Holding)
		}
	}
}
