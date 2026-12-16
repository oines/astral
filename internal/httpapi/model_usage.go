package httpapi

import (
	"net/http"
	"strconv"

	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/httpcontract"
	"github.com/oines/astral/internal/modelusage"
)

func (a *API) modelUsageRoutes() {
	var service *modelusage.Service
	if h := a.Config.Harness; h != nil {
		service = modelusage.New(h.Store, h.CoreStore, h.Timezone)
	}
	days := httpcontract.Parameter{Name: "days", Type: "integer", Description: "Calendar days including today in the Server's configured timezone (7, 14 or 30). Defaults to 30."}
	route[httpcontract.Empty, modelusage.Overview](a, "GET", "/usage/models", "getModelUsage", "Usage", func(r *http.Request, _ httpcontract.Empty) (modelusage.Overview, error) {
		n, err := usageDays(r)
		if err != nil {
			return modelusage.Overview{}, err
		}
		return service.Overview(r.Context(), n)
	}, days)
	route[httpcontract.Empty, modelusage.Page](a, "GET", "/sessions/{id}/usage", "getSessionUsage", "Usage", func(r *http.Request, _ httpcontract.Empty) (modelusage.Page, error) {
		n, err := usageDays(r)
		if err != nil {
			return modelusage.Page{}, err
		}
		q := r.URL.Query()
		optional := func(key string) *string {
			if q.Has(key) {
				return new(q.Get(key))
			}
			return nil
		}
		return service.Timeline(r.Context(), r.PathValue("id"), modelusage.Query{
			Days: n, Day: q.Get("day"), ProfileID: q.Get("profile_id"), ModelID: optional("model_id"), ProviderID: optional("provider_id"),
			Cursor: q.Get("cursor"), Limit: limit(r, 50),
		})
	}, days, httpcontract.Parameter{Name: "day", Description: "Optional YYYY-MM-DD within the requested range."},
		httpcontract.Parameter{Name: "profile_id"},
		httpcontract.Parameter{Name: "model_id", Description: "Original model ID. Pass an empty string to select unknown values."},
		httpcontract.Parameter{Name: "provider_id", Description: "Original provider ID. Pass an empty string to select unknown values."},
		httpcontract.Parameter{Name: "cursor"}, httpcontract.Parameter{Name: "limit", Type: "integer"})
}

func usageDays(r *http.Request) (int, error) {
	value := r.URL.Query().Get("days")
	if value == "" {
		return 30, nil
	}
	n, err := strconv.Atoi(value)
	if err != nil || (n != 7 && n != 14 && n != 30) {
		return 0, domain.Invalid("days must be 7, 14 or 30")
	}
	return n, nil
}
