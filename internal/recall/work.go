package recall

import (
	"context"
	"net/url"

	"github.com/oines/astral/internal/domain"
)

type WorkLocation struct {
	SessionID string `json:"session_id"`
	Ref       string `json:"ref"`
	ReadURL   string `json:"read_url"`
}

// WorkLocationFor never infers the branch from the entry's author. Forked
// sessions can share an entry yet have entirely different continuations.
func (s *Service) WorkLocationFor(ctx context.Context, bot string, source domain.WorkSource) (WorkLocation, error) {
	if source.EntryID == "" || source.SessionID == "" || source.RolloutID == "" || source.HeadID == "" {
		return WorkLocation{}, domain.Missing("history anchor", "")
	}
	if _, err := s.authorize(ctx, bot, source.SessionID); err != nil {
		return WorkLocation{}, err
	}
	token := encode(reference{Version: 1, SessionID: source.SessionID, RolloutID: source.RolloutID, HeadID: source.HeadID, EntryID: source.EntryID, Part: source.Part, Start: source.Start, End: source.End})
	return WorkLocation{SessionID: source.SessionID, Ref: token, ReadURL: "/v1/sessions/" + url.PathEscape(source.SessionID) + "/history?around=" + url.QueryEscape(token)}, nil
}

// WorkEvidence validates a client-supplied reference against committed
// history before letting a caller cite it in another session.
func (s *Service) WorkEvidence(ctx context.Context, bot, token string) (domain.WorkSource, error) {
	var ref reference
	if err := decode(token, &ref); err != nil {
		return domain.WorkSource{}, err
	}
	zero := 0
	page, err := s.Read(ctx, bot, ref.SessionID, ReadRequest{Around: token, Before: &zero, After: &zero, Length: 1})
	if err != nil {
		return domain.WorkSource{}, err
	}
	if len(page.Items) != 1 {
		return domain.WorkSource{}, domain.Missing("history anchor", "")
	}
	return domain.WorkSource{Kind: "entry", SessionID: ref.SessionID, RolloutID: ref.RolloutID, HeadID: ref.HeadID, EntryID: ref.EntryID, Part: ref.Part, Start: ref.Start, End: ref.End, CreatedAt: page.Items[0].Time}, nil
}

func SourcePart(token string) (string, int) {
	var ref reference
	if decode(token, &ref) != nil {
		return "", -1
	}
	return ref.EntryID, ref.Part
}
