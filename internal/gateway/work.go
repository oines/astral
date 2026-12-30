package gateway

import (
	"net/http"
	"strings"

	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/httpcontract"
	"github.com/oines/astral/internal/recall"
	"github.com/oines/astral/internal/workgraph"
)

type CiteHistory struct {
	Ref string `json:"ref"`
}
type WorkAnchor struct {
	ID string `json:"id"`
}

const workReferencesPath = "/v1/work-anchors"

func (s *Service) historyReferences(r *http.Request) bool {
	return s.Contract.Paths[workReferencesPath] != nil && (s.Harness == nil || s.Harness.WorkGraphAvailable(binding(r).SessionID))
}

func (s *Service) workRoutes() {
	register(s, "GET", workReferencesPath+"/{id}", "resolveWorkAnchor", func(r *http.Request, _ httpcontract.Empty) (recall.WorkLocation, error) {
		b := binding(r)
		if !s.Harness.WorkGraphAvailable(b.SessionID) {
			return recall.WorkLocation{}, domain.Missing("endpoint", "")
		}
		id := r.PathValue("id")
		source, err := s.Harness.WorkGraph.Resolve(r.Context(), b.AgentID, b.SessionID, id)
		if domain.IsMissing(err) && (strings.HasPrefix(id, "u_") || strings.HasPrefix(id, "r_") || strings.HasPrefix(id, "w_")) {
			if syncErr := s.Harness.SyncWorkAnchor(r.Context(), b.SessionID, id); syncErr != nil {
				return recall.WorkLocation{}, syncErr
			}
			source, err = s.Harness.WorkGraph.Resolve(r.Context(), b.AgentID, b.SessionID, id)
		}
		if err != nil {
			return recall.WorkLocation{}, err
		}
		return s.Harness.Recall.WorkLocationFor(r.Context(), b.AgentID, source)
	})
	register(s, "POST", workReferencesPath, "citeHistory", func(r *http.Request, input CiteHistory) (WorkAnchor, error) {
		b := binding(r)
		if !s.Harness.WorkGraphAvailable(b.SessionID) {
			return WorkAnchor{}, domain.Missing("endpoint", "")
		}
		e, err := s.Harness.Recall.WorkEvidence(r.Context(), b.AgentID, input.Ref)
		if err != nil {
			return WorkAnchor{}, err
		}
		id, err := s.Harness.WorkGraph.Cite(r.Context(), b.AgentID, b.SessionID, e)
		return WorkAnchor{ID: id}, err
	})
}

func (s *Service) linkSearch(r *http.Request, page *recall.SearchPage) {
	b := binding(r)
	if !s.Harness.WorkGraphAvailable(b.SessionID) || len(page.Hits) == 0 {
		return
	}
	locations := make([]workgraph.Location, len(page.Hits))
	for i, hit := range page.Hits {
		locations[i] = workgraph.Location{SessionID: hit.SessionID, EntryID: hit.EntryID, Part: hit.Part}
	}
	links, _ := s.Harness.WorkGraph.Related(r.Context(), b.AgentID, b.SessionID, locations)
	for i, p := range locations {
		page.Hits[i].WorkIDs = links[p]
	}
}
func (s *Service) linkSteps(r *http.Request, page *recall.OutlinePage) {
	b := binding(r)
	if !s.Harness.WorkGraphAvailable(b.SessionID) || len(page.Items) == 0 {
		return
	}
	locations := make([]workgraph.Location, len(page.Items))
	for i, step := range page.Items {
		entry, part := recall.SourcePart(step.Ref)
		locations[i] = workgraph.Location{SessionID: page.SessionID, EntryID: entry, Part: part}
		if step.ResultRef != "" {
			entry, part = recall.SourcePart(step.ResultRef)
			locations = append(locations, workgraph.Location{SessionID: page.SessionID, EntryID: entry, Part: part})
		}
	}
	links, _ := s.Harness.WorkGraph.Related(r.Context(), b.AgentID, b.SessionID, locations)
	at := len(page.Items)
	for i := range page.Items {
		page.Items[i].WorkIDs = links[locations[i]]
		if page.Items[i].ResultRef != "" {
			page.Items[i].ResultWorkIDs = links[locations[at]]
			at++
		}
	}
}
