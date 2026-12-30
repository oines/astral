package httpapi

import (
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/httpcontract"
	"github.com/oines/astral/internal/workgraph"
)

var workGraphParameters = []httpcontract.Parameter{
	{Name: "filter"}, {Name: "q"}, {Name: "ids"}, {Name: "anchor"}, {Name: "view"},
	{Name: "entry_id"}, {Name: "execution_id"}, {Name: "input_id"}, {Name: "session_id"},
	{Name: "child_session_id"}, {Name: "ref"}, {Name: "since", Type: "integer"}, {Name: "cursor"}, {Name: "limit", Type: "integer"}, {Name: "watch"},
}

func (a *API) RegisterWorkGraph() {
	a.workGraph = true
	const path = "/agents/{id}/work-graph"
	route(a, "GET", path, "workGraph", "Work graph", func(r *http.Request, _ httpcontract.Empty) (workgraph.WorkPage, error) {
		view, err := workGraphView(r)
		if err != nil {
			return workgraph.WorkPage{}, err
		}
		return a.Config.Harness.WorkGraph.Owner(r.Context(), r.PathValue("id"), view)
	}, workGraphParameters...)
	route(a, "POST", path, "manageWorkGraph", "Work graph", func(r *http.Request, action workgraph.WorkAction) (workgraph.WorkPage, error) {
		page, err := a.Config.Harness.WorkGraph.Manage(r.Context(), r.PathValue("id"), action)
		if page.Nodes == nil {
			page.Nodes = []domain.WorkNode{}
		}
		if page.Sources == nil {
			page.Sources = []domain.WorkSource{}
		}
		return page, err
	})
}

func workGraphView(r *http.Request) (workgraph.View, error) {
	v := r.URL.Query()
	view := workgraph.View{Anchor: v.Get("anchor"), Cursor: v.Get("cursor")}
	for name := range v {
		if !slices.ContainsFunc(workGraphParameters, func(p httpcontract.Parameter) bool { return name == p.Name }) {
			return view, domain.Invalid("Unknown work graph parameter")
		}
	}
	var err error
	number := func(k string) int64 {
		if !v.Has(k) || err != nil {
			return 0
		}
		n, e := strconv.ParseInt(v.Get(k), 10, 64)
		if e != nil || n < 0 {
			err = domain.Invalid("Invalid work " + k)
		}
		return n
	}
	q := domain.WorkQuery{
		SessionID: v.Get("session_id"), ChildSessionID: v.Get("child_session_id"), Ref: v.Get("ref"), EntryID: v.Get("entry_id"),
		InputID: v.Get("input_id"), ExecutionID: v.Get("execution_id"), Search: v.Get("q"),
		Since: number("since"), Limit: int(number("limit")),
	}
	switch v.Get("filter") {
	case "", "active", "all":
		q.Filter = "active"
	case "trash":
		q.Filter = "trash"
	default:
		err = domain.Invalid("Unknown work filter")
	}
	switch v.Get("view") {
	case "":
	case "map":
		view.Map = true
	default:
		err = domain.Invalid("Unknown work graph view")
	}
	if v.Has("ids") {
		q.IDs = strings.Split(v.Get("ids"), ",")
	}
	if v.Get("watch") != "" {
		view.Watch = strings.Split(v.Get("watch"), ",")
	}
	view.Query = q
	return view, err
}
