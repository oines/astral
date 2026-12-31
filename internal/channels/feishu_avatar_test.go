package channels

import (
	"bytes"
	"image"
	"image/png"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/oines/astral/internal/domain"
)

func TestFeishuChatAvatar(t *testing.T) {
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	const url = "https://p3-lark-file.byteimg.com/img/lark-avatar/avatar.jpg?signature=temporary"
	for _, tc := range []struct {
		name, kind, mode, avatar string
		ok, missing              bool
	}{
		{"group", "group", "group", url, true, false},
		{"topic", "group", "topic", url, true, false},
		{"private", "private", "p2p", url, true, false},
		{"no photo", "private", "p2p", "", false, true},
		{"wrong kind", "private", "group", url, false, true},
		{"unsafe URL", "group", "group", "https://feishucdn.com.example.test/photo", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &http.Client{Transport: avatarTransport(func(r *http.Request) (*http.Response, error) {
				if r.Method != http.MethodGet {
					t.Fatal("unexpected method")
				}
				var body []byte
				switch r.URL.String() {
				case "https://open.feishu.cn/open-apis/im/v1/chats/oc_selected":
					if r.Header.Get("Authorization") != "Bearer tenant-token" {
						t.Fatal("expected tenant token")
					}
					body = encoded(map[string]any{"code": 0, "data": map[string]string{"chat_mode": tc.mode, "avatar": tc.avatar}})
				case url:
					if !tc.ok || r.Header.Get("Authorization") != "" {
						t.Fatal("unexpected CDN request or credentials")
					}
					body = picture.Bytes()
				default:
					t.Fatalf("unexpected request to %v", r.URL)
				}
				return &http.Response{StatusCode: 200, ContentLength: int64(len(body)), Body: io.NopCloser(bytes.NewReader(body))}, nil
			})}
			f := &feishu{config: FeishuConfig{BaseURL: "https://open.feishu.cn"}, client: client, access: &channelAccessToken{value: "tenant-token", until: time.Now().Add(time.Hour)}}
			file, err := f.chatAvatar(t.Context(), domain.Conversation{Kind: tc.kind, ExternalID: "oc_selected"})
			if !tc.ok {
				if err == nil || domain.IsMissing(err) != tc.missing || file.Body != nil {
					t.Fatalf("expected fallback, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer file.Body.Close()
			raw, err := io.ReadAll(file.Body)
			if err != nil || !bytes.Equal(raw, picture.Bytes()) {
				t.Fatalf("avatar mismatch: %v", err)
			}
		})
	}
}
