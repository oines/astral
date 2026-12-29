package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"reflect"

	"github.com/oines/astral/internal/httpcontract"
	"github.com/oines/astral/internal/persistence"
)

// Owner authorization runs first. Never reuse an ETag across workspaces or
// process restarts. Read both generations before projecting the directory so
// a concurrent commit invalidates even an in-flight response.
func directoryRoute[T any](a *API, path, id, tag string, live func() uint64, read func(context.Context) ([]T, error), kinds ...string) {
	path = "/api/v1" + path
	op := httpcontract.Operation{Method: http.MethodGet, Path: path, ID: id, Tag: tag, Auth: true, Request: reflect.TypeFor[httpcontract.Empty](), Response: reflect.TypeFor[[]T]()}
	a.Contract.Describe(op)
	h := a.Config.Harness
	if h == nil {
		return
	}
	keys := make([]persistence.ChangeKey, len(kinds))
	for i, kind := range kinds {
		keys[i] = persistence.ChangeKey{Kind: kind}
	}
	watch := h.Store.Watch(keys...)
	a.mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
		etag := fmt.Sprintf(`W/"%s-%s-%d-%d"`, h.RuntimeID, id, watch.Version(), live())
		w.Header().Set("Cache-Control", "private, no-cache")
		if r.Header.Get("If-None-Match") == etag {
			w.Header().Set("ETag", etag)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		rows, err := read(r.Context())
		if err != nil {
			httpcontract.Failure(w, r, err)
			return
		}
		w.Header().Set("ETag", etag)
		httpcontract.JSON(w, http.StatusOK, rows)
	})
}
