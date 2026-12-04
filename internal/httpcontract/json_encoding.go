package httpcontract

import (
	"compress/gzip"
	"io"
	"net/http"
	"strconv"
	"strings"
)

const minimumJSONCompressionBytes = 1024

// JSONStream negotiates encoding for an already selected JSON representation.
// It holds at most one KiB while deciding whether compression is worthwhile.
func JSONStream(w http.ResponseWriter, r *http.Request, status int) io.WriteCloser {
	w.Header().Add("Vary", "Accept-Encoding")
	if r.Method == http.MethodHead || r.Header.Get("Range") != "" || w.Header().Get("Content-Encoding") != "" ||
		!acceptsGzip(strings.Join(r.Header.Values("Accept-Encoding"), ",")) {
		w.WriteHeader(status)
		return identityJSONWriter{w}
	}
	return &gzipJSONWriter{response: w, status: status}
}

func acceptsGzip(header string) bool {
	wildcard := false
	for encoding := range strings.SplitSeq(header, ",") {
		name, parameters, _ := strings.Cut(encoding, ";")
		name = strings.ToLower(strings.TrimSpace(name))
		if name != "gzip" && name != "*" {
			continue
		}
		quality := 1.0
		for parameter := range strings.SplitSeq(parameters, ";") {
			key, value, ok := strings.Cut(parameter, "=")
			if ok && strings.EqualFold(strings.TrimSpace(key), "q") {
				quality, _ = strconv.ParseFloat(strings.TrimSpace(value), 64)
			}
		}
		allowed := quality > 0 && quality <= 1
		if name == "gzip" {
			return allowed
		}
		wildcard = allowed
	}
	return wildcard
}

type identityJSONWriter struct {
	io.Writer
}

func (identityJSONWriter) Close() error { return nil }

type gzipJSONWriter struct {
	response http.ResponseWriter
	status   int
	pending  []byte
	gzip     *gzip.Writer
}

func (w *gzipJSONWriter) Write(data []byte) (int, error) {
	if w.gzip != nil {
		return w.gzip.Write(data)
	}
	if len(w.pending)+len(data) < minimumJSONCompressionBytes {
		w.pending = append(w.pending, data...)
		return len(data), nil
	}
	encoder, err := gzip.NewWriterLevel(w.response, gzip.BestSpeed)
	if err != nil {
		return 0, err
	}
	w.gzip = encoder
	w.response.Header().Set("Content-Encoding", "gzip")
	w.response.Header().Del("Content-Length")
	w.response.WriteHeader(w.status)
	if len(w.pending) > 0 {
		_, err = encoder.Write(w.pending)
		w.pending = nil
		if err != nil {
			return 0, err
		}
	}
	return encoder.Write(data)
}

func (w *gzipJSONWriter) Close() error {
	if w.gzip != nil {
		return w.gzip.Close()
	}
	w.response.WriteHeader(w.status)
	if len(w.pending) == 0 {
		return nil
	}
	_, err := w.response.Write(w.pending)
	return err
}
