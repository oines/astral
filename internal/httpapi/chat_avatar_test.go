package httpapi

import (
	"bytes"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/oines/astral/internal/testkit"
)

type avatarTransport func(*http.Request) (*http.Response, error)

func (transport avatarTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return transport(req)
}

func checkAvatarResponse(t *testing.T, response *http.Response, want int) {
	t.Helper()
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil || response.StatusCode != want {
		t.Fatalf("avatar status %d, want %d, read error %v", response.StatusCode, want, err)
	}
	if response.Header.Get("Cache-Control") != "private, no-store" || response.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("avatar response missing privacy headers: %v", response.Header)
	}
	if want == http.StatusNoContent {
		if len(body) != 0 || response.Header.Get("Content-Type") != "" {
			t.Fatal("unavailable avatar exposed a response body or media type")
		}
		return
	}
	if _, err := png.Decode(bytes.NewReader(body)); err != nil || response.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("invalid avatar PNG response: %v", err)
	}
}

func TestBindingAvatarOwnerOnly(t *testing.T) {
	p := testkit.New(t, 0, nil)
	api, server := apiFixture(t, p)
	binding := invalidationBindChat(t, p, api)
	suffix := "/bindings/" + binding.ID + "/avatar"
	path := "/api/v1" + suffix
	var photo bytes.Buffer
	if err := png.Encode(&photo, image.NewRGBA(image.Rect(0, 0, 32, 32))); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	api.Config.Channels.Client = &http.Client{Transport: avatarTransport(func(req *http.Request) (*http.Response, error) {
		calls.Add(1)
		var body []byte
		switch req.URL.Path {
		case "/botevent-fixture-token/getChat":
			body = []byte(`{"ok":true,"result":{"id":-100,"type":"group","photo":{"small_file_id":"small"}}}`)
		case "/botevent-fixture-token/getFile":
			body = testkit.JSON(map[string]any{"ok": true, "result": map[string]any{"file_path": "photos/chat.png", "file_size": photo.Len()}})
		case "/file/botevent-fixture-token/photos/chat.png":
			body = photo.Bytes()
		default:
			t.Errorf("unexpected avatar request %s", req.URL.Path)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(body))}, nil
	})}

	token := resourceBotToken(t, p, server)
	decodeModelResponse[map[string]any](t, request(t, p.Context, server, "GET", path, nil, false), http.StatusUnauthorized)
	decodeModelResponse[map[string]any](t, bearerRequest(t, p.Context, server, "GET", path, token), http.StatusUnauthorized)
	resourceBotRequest(t, p, server, token, "GET", suffix, nil, http.StatusNotFound)
	if calls.Load() != 0 {
		t.Fatal("unauthorized avatar request reached Telegram")
	}
	checkAvatarResponse(t, request(t, p.Context, server, "GET", path, nil, true), http.StatusOK)
	if err := api.Config.Channels.Unbind(p.Context, binding.ID, binding.Revision); err != nil {
		t.Fatal(err)
	}
	before := calls.Load()
	checkAvatarResponse(t, request(t, p.Context, server, "GET", path, nil, true), http.StatusNoContent)
	if calls.Load() != before || p.Requests.Load() != 0 {
		t.Fatal("retired binding contacted Telegram or avatar reads invoked the model")
	}
}

func TestBindingAvatarUnavailability(t *testing.T) {
	p := testkit.New(t, 0, nil)
	api, server := apiFixture(t, p)
	binding := invalidationBindChat(t, p, api)
	for _, id := range []string{binding.ID, "missing"} {
		checkAvatarResponse(t, request(t, p.Context, server, "GET", "/api/v1/bindings/"+id+"/avatar", nil, true), http.StatusNoContent)
	}
	workspace := NewWorkspace(Config{})
	workspace.registerChatAvatar()
	result := httptest.NewRecorder()
	workspace.ServeHTTP(result, httptest.NewRequest("GET", "/api/v1/bindings/missing/avatar", nil))
	checkAvatarResponse(t, result.Result(), http.StatusNoContent)
}
