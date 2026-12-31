package httpapi

import (
	"context"
	"net/http"
	"strconv"
	"testing"

	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/harness"
	"github.com/oines/astral/internal/testkit"
)

func TestOwnerSessionOrganization(t *testing.T) {
	p := testkit.New(t, 0, func(context.Context, int, map[string]any) any { return testkit.Text("ok") })
	_, server := apiFixture(t, p)
	call := func(method, path string, in, out any, status int) {
		t.Helper()
		scheduleOwnerCall(t, p, server, method, "/api/v1"+path, in, out, status)
	}
	var group domain.SessionGroup
	call("POST", "/session-groups", harness.GroupInput{AgentID: p.Agent.ID, Name: "  产品  ", Instructions: "回答中文"}, &group, http.StatusOK)
	if group.ID == "" || group.Name != "产品" || group.Revision != 1 {
		t.Fatalf("group %#v", group)
	}
	var bootstrap Bootstrap
	call("GET", "/bootstrap?compact=true", nil, &bootstrap, http.StatusOK)
	if len(bootstrap.SessionGroups) != 1 || bootstrap.SessionGroups[0].Instructions != "回答中文" {
		t.Fatal("group not retained")
	}
	var fresh harness.View
	call("POST", "/sessions", SessionInput{Title: "check", AgentID: p.Agent.ID, GroupID: group.ID}, &fresh, http.StatusOK)
	if fresh.GroupID != group.ID {
		t.Fatal("created outside group")
	}
	id := p.Session.ID
	path := "/sessions/" + id
	call("PATCH", path, map[string]any{"group_id": group.ID, "pinned": true}, nil, http.StatusOK)
	call("PATCH", path, map[string]any{"group_id": "absent", "pinned": false}, nil, http.StatusNotFound)
	record := func(id string) domain.Session {
		t.Helper()
		var s domain.Session
		if err := p.Store.Get(p.Context, "sessions", id, &s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	if got := record(id); !got.Pinned || got.GroupID != group.ID {
		t.Fatalf("partial edit %+v", got)
	}
	other := domain.Agent{Name: "other", DefaultModelID: p.Profile.ID}
	if err := p.Harness.SaveAgent(p.Context, &other); err != nil {
		t.Fatal(err)
	}
	call("POST", "/sessions", SessionInput{Title: "refused", AgentID: other.ID, GroupID: group.ID}, nil, http.StatusForbidden)
	call("POST", "/session-groups", harness.GroupInput{ID: group.ID, Revision: group.Revision, AgentID: other.ID, Name: "other"}, nil, http.StatusForbidden)
	before := group.Revision
	edit := harness.GroupInput{ID: group.ID, AgentID: p.Agent.ID, Revision: before, Name: "edited"}
	call("POST", "/session-groups", edit, &group, http.StatusOK)
	call("POST", "/session-groups", edit, nil, http.StatusConflict)
	remove := "/session-groups/" + group.ID + "?revision="
	call("DELETE", remove+strconv.FormatInt(before, 10), nil, nil, http.StatusConflict)
	if record(id).GroupID != group.ID {
		t.Fatal("stale deletion changed membership")
	}
	call("DELETE", remove+strconv.FormatInt(group.Revision, 10), nil, nil, http.StatusOK)
	if record(id).GroupID != "" || record(fresh.ID).GroupID != "" || !record(id).Pinned {
		t.Fatal("failed to clear membership while retaining pin")
	}
	call("PATCH", path, map[string]any{"history_only": true, "pinned": false}, nil, http.StatusBadRequest)
	if got := record(id); got.HistoryOnly || !got.Pinned || got.Archived {
		t.Fatal("manual hiding must not change the session")
	}
	call("PATCH", path, map[string]any{"archived": true}, nil, http.StatusOK)
	if got := record(id); !got.Archived || got.HistoryOnly {
		t.Fatal("archive should seal the session")
	}
	call("PATCH", path, map[string]any{"archived": false}, nil, http.StatusOK)
	if got := record(id); got.Archived || got.HistoryOnly || !got.Pinned {
		t.Fatal("restore should preserve the original placement")
	}
	call("POST", path+"/inputs", harness.InputRequest{ID: "owner-1", Text: "hello"}, nil, http.StatusOK)
	if got := record(id); got.HistoryOnly || got.OwnerActivityAt == "" {
		t.Fatalf("owner participation did not restore session %+v", got)
	}
}
