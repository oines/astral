package httpapi

import (
	"net/http"
	"strconv"

	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/httpcontract"
	"github.com/oines/astral/internal/modelusage"
)

func (a *API) RegisterModelUsage() {
	var service *modelusage.Service
	if h := a.Config.Harness; h != nil {
		service = modelusage.New(h.Store, h.CoreStore, h.Timezone)
	}
	days := httpcontract.Parameter{Name: "days", Type: "integer", Description: "Calendar days including today in the Server's configured timezone (7 or 30). Defaults to 30."}
	route[httpcontract.Empty, modelusage.Overview](a, "GET", "/usage/models", "getModelUsage", "Usage", func(r *http.Request, _ httpcontract.Empty) (modelusage.Overview, error) {
		n, err := usageDays(r)
		if err != nil {
			return modelusage.Overview{}, err
		}
		return service.Overview(r.Context(), n)
	}, days)
}

func usageDays(r *http.Request) (int, error) {
	value := r.URL.Query().Get("days")
	if value == "" {
		return 30, nil
	}
	n, err := strconv.Atoi(value)
	if err != nil || (n != 7 && n != 30) {
		return 0, domain.Invalid("days must be 7 or 30")
	}
	return n, nil
}
