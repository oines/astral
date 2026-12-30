package httpapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/oines/astral/internal/gateway"
	"github.com/oines/astral/internal/harness"
	"github.com/oines/astral/internal/messages"
	"github.com/oines/astral/internal/testkit"
)

func TestSVGAttachmentsKeepOriginalsAlongsidePNG(t *testing.T) {
	const svg = `<svg xmlns="http://www.w3.org/2000/svg" width="8" height="8"><circle r="3"/></svg>`
	const png = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aK7kAAAAASUVORK5CYII="
	requests := make(chan []byte, 2)
	p := testkit.New(t, 1, func(_ context.Context, _ int, body map[string]any) any {
		requests <- testkit.JSON(body["messages"])
		return testkit.Text("seen")
	})
	_, server := apiFixture(t, p)
	session := "/api/v1/sessions/" + p.Session.ID
	call := func(method, path string, body io.Reader) []byte {
		t.Helper()
		resp := request(t, p.Context, server, method, path, body, true)
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("%s %s: HTTP %d, %s, %v", method, path, resp.StatusCode, data, err)
		}
		return data
	}
	upload := func(name string, body io.Reader) UploadedAttachment {
		t.Helper()
		var file UploadedAttachment
		if err := json.Unmarshal(call("POST", session+"/attachments?name="+name, body), &file); err != nil {
			t.Fatal(err)
		}
		return file
	}
	web := upload("uploaded.svg", strings.NewReader(svg))
	// Even a recognized extension can contain bytes that Core cannot decode.
	misnamed := upload("misnamed.png", strings.NewReader(svg))
	image := upload("tiny.png", base64.NewDecoder(base64.StdEncoding, strings.NewReader(png)))
	in := localReferenceFixture(t, p)
	in.Path = filepath.Join(t.TempDir(), "original.svg")
	if err := os.WriteFile(in.Path, []byte(svg), 0600); err != nil {
		t.Fatal(err)
	}
	desktop := postReference(t, p, server, in, 200)
	input := harness.InputRequest{ID: "mixed", Text: "Compare the icons", Files: []string{web.URI, desktop.URI, misnamed.URI, image.URI}}
	call("POST", session+"/inputs", bytes.NewReader(testkit.JSON(input)))
	p.Idle(t, p.Session.ID)

	var history gateway.HistoryPage
	if err := json.Unmarshal(call("GET", session+"/history", nil), &history); err != nil {
		t.Fatal(err)
	}
	var text string
	var meta messages.Metadata
	for _, entry := range history.Entries {
		if entry.Message == nil || entry.Message.Role != "user" {
			continue
		}
		parts := entry.Message.Content
		if len(parts) != 2 || parts[1].Type != "image" || parts[1].URL != image.URI {
			t.Fatalf("expected only the PNG as a native image: %+v", parts)
		}
		text = parts[0].Text
		if err := json.Unmarshal(entry.Message.Metadata, &meta); err != nil {
			t.Fatal(err)
		}
		break
	}
	if !strings.Contains(text, input.Text) || len(meta.Files) != len(input.Files) {
		t.Fatal("history lost the user's text or attachments")
	}
	for i, attachment := range []UploadedAttachment{web, desktop, misnamed} {
		file := meta.Files[i]
		if file.ID != attachment.File.ID || file.Path != attachment.File.Path || file.MediaType != attachment.File.MediaType {
			t.Fatalf("SVG metadata changed: %+v", file)
		}
		if !strings.Contains(text, `type="file" name="`+file.DisplayName+`"`) ||
			!strings.Contains(text, `mime="`+messages.Escape(file.MediaType)+`"`) ||
			!strings.Contains(text, attachment.URI) || !strings.Contains(text, messages.Escape(file.Path)) {
			t.Errorf("missing SVG reference for %s in %s", file.DisplayName, text)
		}
		if got := call("GET", "/api/v1/files/"+file.ID+"/content"+fileQuery(p.Session.ID, ""), nil); string(got) != svg {
			t.Errorf("original %s changed: %s", file.DisplayName, got)
		}
	}
	select {
	case body := <-requests:
		if !bytes.Contains(body, testkit.JSON(text)) || bytes.Count(body, []byte("data:image/")) != 1 ||
			!bytes.Contains(body, []byte("data:image/png;base64,"+png)) {
			t.Fatal("model did not receive the same file references and one PNG")
		}
	default:
		t.Fatal("model did not receive the message")
	}

	reuse := harness.InputRequest{ID: "reuse", Files: []string{web.URI, desktop.URI}}
	call("POST", session+"/inputs", bytes.NewReader(testkit.JSON(reuse)))
	p.Idle(t, p.Session.ID)
}
