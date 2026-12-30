package filestream

import (
	"errors"
	"testing"

	"github.com/oines/astral/internal/domain"
)

func TestModelImageCandidates(t *testing.T) {
	for _, mime := range []string{"image/png", "image/jpeg", "image/gif", "image/webp", "image/bmp", "image/x-ms-bmp", "image/apng", "image/PNG; charset=binary"} {
		if !ModelImage(domain.FileRef{MediaType: mime}) {
			t.Errorf("missing visual input candidate for %s", mime)
		}
	}
	for _, mime := range []string{"image/svg+xml", "image/avif", "image/heic", "image/tiff", "image/x-icon", "image/vnd.adobe.photoshop", "application/pdf"} {
		if ModelImage(domain.FileRef{MediaType: mime}) {
			t.Errorf("%s should stay a file", mime)
		}
	}
}

func TestPathSourceWithoutComputers(t *testing.T) {
	s := &Service{}
	b := domain.ExecutionBinding{AgentID: "bot", SessionID: "session"}
	uri := PathURL("pc", "/report.png")
	_, statErr := s.StatSource(t.Context(), b, "", uri)
	_, _, openErr := s.OpenSource(t.Context(), b, "", uri)
	for _, err := range []error{statErr, openErr} {
		var problem *domain.Error
		if !errors.As(err, &problem) || problem.Code != "offline" {
			t.Fatalf("expected disabled Computer error, got %v", err)
		}
	}
}

func TestPathURLEscapesNativePathOnce(t *testing.T) {
	// The Web's file preview decodes the same Windows path from assistant Markdown.
	path := `C:\报告\a+b %2F #.png`
	want := "astral-file://PC_MiX?path=C%3A%5C%E6%8A%A5%E5%91%8A%5Ca%2Bb+%252F+%23.png"
	if got := PathURL("PC_MiX", path); got != want {
		t.Fatalf("encoded URI %q, want %q", got, want)
	}
}
