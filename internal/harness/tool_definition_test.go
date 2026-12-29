package harness

import (
	"encoding/json"
	"reflect"
	"testing"

	core "github.com/oines/astral-core"
)

func TestToolDefinitionComparisonMatchesPersistedJSON(t *testing.T) {
	original := core.ToolDefinition{Name: "work", Version: "one", Description: "Inspect work.", Parameters: json.RawMessage(`{"type":"object"}`)}
	check := func(name string, def core.ToolDefinition) {
		t.Helper()
		same := sameToolDefinition(original, def)
		if same != jsonEqual(original, def) {
			t.Errorf("different persisted comparison for %s: %v", name, same)
		}
	}
	check("unchanged", original)
	equivalent := original
	equivalent.Parameters = json.RawMessage(" {\n \"type\": \"object\" } ")
	check("formatted parameters", equivalent)
	// Cover every persisted field, including any added by a future Core version.
	for i := range reflect.TypeOf(original).NumField() {
		next := original
		field := reflect.ValueOf(&next).Elem().Field(i)
		name := reflect.TypeOf(next).Field(i).Name
		switch field.Kind() {
		case reflect.String:
			field.SetString(field.String() + "x")
		case reflect.Bool:
			field.SetBool(!field.Bool())
		case reflect.Slice:
			field.SetBytes([]byte(`{"type":"string"}`))
		default:
			t.Fatalf("add comparison coverage for %s", name)
		}
		check(name, next)
	}
}
