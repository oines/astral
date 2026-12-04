package httpcontract

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestJSONStreamNegotiatesAtTheThresholdAndPreservesBytes(t *testing.T) {
	for _, test := range []struct {
		name, accept, requestRange string
		size                       int
		gzip                       bool
	}{
		{name: "small", accept: "gzip", size: 1023},
		{name: "threshold", accept: "br, gzip;q=0.5", size: 1024, gzip: true},
		{name: "disabled", accept: "*;q=1,gzip;q=0", size: 2048},
		{name: "range", accept: "gzip", requestRange: "bytes=0-2047", size: 2048},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, "/", nil)
			request.Header.Set("Accept-Encoding", test.accept)
			request.Header.Set("Range", test.requestRange)
			response := httptest.NewRecorder()
			response.Header().Set("Content-Type", "application/x-ndjson")
			stream := JSONStream(response, request, http.StatusOK)
			text := strings.Repeat("a", test.size)
			for _, part := range []string{text[:700], text[700:]} {
				if n, err := io.WriteString(stream, part); err != nil || n != len(part) {
					t.Fatalf("write = %d, %v", n, err)
				}
			}
			if err := stream.Close(); err != nil {
				t.Fatal(err)
			}
			if response.Header().Get("Vary") != "Accept-Encoding" {
				t.Fatal("representation negotiation omitted Vary")
			}
			if (response.Header().Get("Content-Encoding") == "gzip") != test.gzip {
				t.Fatalf("Content-Encoding = %q", response.Header().Get("Content-Encoding"))
			}
			var body io.Reader = response.Body
			if test.gzip {
				reader, err := gzip.NewReader(body)
				if err != nil {
					t.Fatal(err)
				}
				defer reader.Close()
				body = reader
			}
			payload, err := io.ReadAll(body)
			if err != nil || string(payload) != text {
				t.Fatalf("response changed: bytes=%d err=%v", len(payload), err)
			}
		})
	}
}
