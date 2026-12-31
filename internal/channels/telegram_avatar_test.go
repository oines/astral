package channels

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/oines/astral/internal/domain"
)

func TestTelegramChatAvatar(t *testing.T) {
	for _, tc := range []struct {
		kind, id, topic string
	}{
		{"private", "4503599627370450", ""},
		{"group", "-12345", ""},
		{"channel", "-100002", ""},
		{"topic", "-100003", "88"},
		{"topic", "123456", "77"},
	} {
		t.Run(tc.kind+"/"+tc.id, func(t *testing.T) {
			id, _ := strconv.ParseInt(tc.id, 10, 64)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "POST /bottest/getChat":
					var params map[string]string
					if err := json.NewDecoder(r.Body).Decode(&params); err != nil || len(params) != 1 || params["chat_id"] != tc.id {
						t.Errorf("unexpected getChat parameters: %v (%v)", params, err)
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{
						"id": id, "photo": map[string]any{"small_file_id": "small", "small_file_unique_id": "unique", "big_file_id": "large"},
					}})
				case "POST /bottest/getFile":
					var params map[string]string
					if err := json.NewDecoder(r.Body).Decode(&params); err != nil || params["file_id"] != "small" {
						t.Errorf("unexpected getFile parameters: %v (%v)", params, err)
					}
					_, _ = io.WriteString(w, `{"ok":true,"result":{"file_path":"photos/portrait.jpeg","file_size":5}}`)
				case "GET /file/bottest/photos/portrait.jpeg":
					w.Header().Set("Content-Type", "application/octet-stream")
					_, _ = io.WriteString(w, "photo")
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			adapter := &telegram{baseURL: server.URL, token: "test", client: server.Client()}
			got, err := adapter.chatAvatar(t.Context(), domain.Conversation{ExternalID: tc.id, TopicID: tc.topic, Kind: tc.kind})
			if err != nil {
				t.Fatal(err)
			}
			defer got.Body.Close()
			body, err := io.ReadAll(got.Body)
			if err != nil || string(body) != "photo" || got.Size != 5 || got.MediaType != "image/jpeg" {
				t.Fatalf("unexpected download %q, %d, %s: %v", body, got.Size, got.MediaType, err)
			}
		})
	}
}

func TestTelegramChatAvatarRequiresCurrentPhotoOfSelectedChat(t *testing.T) {
	for _, tc := range []struct {
		name, id, response string
		missing            bool
	}{
		{"alias", "@name", "", false},
		{"invalid", "0", "", false},
		{"private_no_photo", "42", `{"id":42,"type":"private"}`, true},
		{"no_small_file", "42", `{"id":42,"photo":{"small_file_unique_id":"not-downloadable","big_file_id":"large"}}`, true},
		{"wrong_chat", "42", `{"id":43,"photo":{"small_file_id":"foreign"}}`, false},
		{"missing_identity", "42", `{"photo":{"small_file_id":"unverified"}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.response == "" || r.URL.Path != "/bottest/getChat" {
					t.Errorf("unexpected avatar request %s", r.URL.Path)
					http.NotFound(w, r)
					return
				}
				_, _ = io.WriteString(w, `{"ok":true,"result":`+tc.response+`}`)
			}))
			defer server.Close()
			adapter := &telegram{baseURL: server.URL, token: "test", client: server.Client()}
			got, err := adapter.chatAvatar(t.Context(), domain.Conversation{ExternalID: tc.id, Kind: "private"})
			if err == nil || domain.IsMissing(err) != tc.missing || got.Body != nil {
				t.Fatalf("expected no download, missing=%v, got error %v", tc.missing, err)
			}
		})
	}
}
