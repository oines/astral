package httpcontract

import (
	"reflect"
	"sync"
	"testing"
)

func TestDeferredDocumentMatchesEager(t *testing.T) {
	eager, lazy := New(), Deferred()
	for _, c := range []*Contract{eager, lazy} {
		c.DescribeContent(Operation{Method: "GET", Path: "/files/{id}", ID: "download", ContentType: "application/octet-stream"})
		c.Describe(Operation{Method: "POST", Path: "/files/{id}", ID: "upload", BinaryInput: true, Response: reflect.TypeFor[OK]()})
		c.Paths["/custom"] = map[string]any{"get": map[string]any{"operationId": "custom"}}
	}
	if lazy.Schemas != nil {
		t.Fatal("eagerly expanded schema")
	}
	var wg sync.WaitGroup
	var docs [8]*Contract
	for i := range docs {
		wg.Go(func() { docs[i] = lazy.Full() })
	}
	wg.Wait()
	for _, c := range docs {
		if c != docs[0] || !reflect.DeepEqual(eager.Document(), c.Document()) {
			t.Fatal("schema expansion differs across callers")
		}
	}
}
