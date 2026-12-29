package httpapi

import (
	"testing"
)

func TestSSEPayloadContract(t *testing.T) {
	c := Contract()
	for path, names := range map[string][]string{
		"/api/v1/auth/events":                                        {"ready"},
		"/api/v1/schedules/events":                                   {"schedules"},
		"/api/v1/wake-endpoints/events":                              {"wake-endpoints"},
		"/api/v1/sessions/{id}/events":                               {"snapshot", "event", "state", "resync"},
		"/api/v1/sessions/{id}/processes/{execution}/output":         {"snapshot", "update", "done"},
		BotAPIPrefix + "/sessions/{id}/processes/{execution}/output": {"snapshot", "update", "done"},
	} {
		op := c.Paths[path].(map[string]any)["get"].(map[string]any)
		types, ok := op["x-astral-events"].(map[string]any)
		if !ok || len(types) != len(names) {
			t.Errorf("%s: payloads %v", path, types)
			continue
		}
		for _, name := range names {
			if types[name] == nil {
				t.Errorf("%s missing %s", path, name)
			}
		}
	}
}
