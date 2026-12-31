package httpapi

import (
	"net/http"
	"strconv"

	"github.com/oines/astral/internal/httpcontract"
)

func (a *API) registerChatAvatar() {
	const path = "/api/v1/bindings/{id}/avatar"
	a.Contract.Describe(httpcontract.Operation{
		Method: http.MethodGet, Path: path, ID: "bindingAvatar", Tag: "Channels",
		Auth: true, ContentType: "image/png",
		Description: "Returns a PNG thumbnail for the current binding, or 204 when unavailable.",
	})
	a.mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if a.Config.Channels == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		image, err := a.Config.Channels.BindingAvatar(r.Context(), r.PathValue("id"))
		if err != nil || len(image) == 0 {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Content-Length", strconv.Itoa(len(image)))
		_, _ = w.Write(image)
	})
}
