package channels

import (
	"bytes"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/oines/astral/internal/domain"
)

func TestQQChatAvatarsUseTheSelectedPeerOrGroup(t *testing.T) {
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	const portrait = "https://thirdqq.qlogo.cn/bqqthird?key=image&s=640"
	for _, tc := range []struct {
		name, kind, externalID, want string
		official                     bool
	}{
		{"NapCat group", "group", "group:456", "https://p.qlogo.cn/gh/456/456/0/", false},
		{"NapCat private", "private", "private:456", "https://q1.qlogo.cn/g?b=qq&nk=456&s=100", false},
		{"official private", "private", "private:USER_01", portrait, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			jar, err := cookiejar.New(nil)
			if err != nil {
				t.Fatal(err)
			}
			cdn, _ := url.Parse(tc.want)
			jar.SetCookies(cdn, []*http.Cookie{{Name: "private", Value: "secret"}})
			profiles, downloads, wantProfiles := 0, 0, 0
			client := &http.Client{Jar: jar, Transport: avatarTransport(func(r *http.Request) (*http.Response, error) {
				if r.Method != http.MethodGet {
					t.Fatalf("unexpected method %v", r.Method)
				}
				body, mediaType := picture.Bytes(), "image/png"
				switch r.URL.String() {
				case "https://bot.example.test/v2/users/USER_01/info":
					profiles++
					if !tc.official || r.Header.Get("Authorization") != "QQBot access-token" || r.Header.Get("X-Union-Appid") != "app" {
						t.Fatal("wrong account for QQ profile")
					}
					body, mediaType = []byte(`{"avatar":"`+portrait+`"}`), "application/json"
				case tc.want:
					downloads++
					if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.Header.Get("X-Union-Appid") != "" {
						t.Fatal("account credentials reached the image server")
					}
				default:
					t.Fatalf("unexpected request to %s", r.URL)
				}
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {mediaType}}, ContentLength: int64(len(body)), Body: io.NopCloser(bytes.NewReader(body))}, nil
			})}
			chat := domain.Conversation{ExternalID: tc.externalID, Kind: tc.kind}
			var download Download
			if tc.official {
				wantProfiles = 1
				download, err = qqAvatarBot(client).chatAvatar(t.Context(), chat)
			} else {
				download, err = (&napcat{client: qqHTTPClient(client)}).chatAvatar(t.Context(), chat)
			}
			if err != nil {
				t.Fatal(err)
			}
			defer download.Body.Close()
			body, err := io.ReadAll(download.Body)
			if err != nil || !bytes.Equal(body, picture.Bytes()) || downloads != 1 || profiles != wantProfiles {
				t.Fatalf("avatar mismatch with %d profile calls and %d downloads: %v", profiles, downloads, err)
			}
		})
	}
}

func qqAvatarBot(client *http.Client) *qqbot {
	return &qqbot{config: QQBotConfig{AppID: "app", BaseURL: "https://bot.example.test"}, client: qqHTTPClient(client), access: &channelAccessToken{value: "access-token", until: time.Now().Add(time.Hour)}}
}

func TestQQChatAvatarMissingIdentityDoesNotCallPlatform(t *testing.T) {
	client := &http.Client{Transport: avatarTransport(func(r *http.Request) (*http.Response, error) {
		t.Fatalf("unexpected request to %s", r.URL)
		return nil, nil
	})}
	for _, chat := range []domain.Conversation{
		{Kind: "private", ExternalID: "group:456"},
		{Kind: "group", ExternalID: "private:456"},
		{Kind: "private", ExternalID: "private:456", TopicID: "topic"},
		{Kind: "private", ExternalID: "private:456?chat=123"},
	} {
		if _, err := qqAvatarBot(client).chatAvatar(t.Context(), chat); !domain.IsMissing(err) {
			t.Fatalf("unexpected official response: %v", err)
		}
		if _, err := (&napcat{client: client}).chatAvatar(t.Context(), chat); !domain.IsMissing(err) {
			t.Fatalf("unexpected NapCat response: %v", err)
		}
	}
	if _, err := qqAvatarBot(client).chatAvatar(t.Context(), domain.Conversation{Kind: "group", ExternalID: "group:456"}); !domain.IsMissing(err) {
		t.Fatalf("QQ Bot cannot substitute a user image for a group: %v", err)
	}
	if _, err := (&napcat{client: client}).chatAvatar(t.Context(), domain.Conversation{Kind: "group", ExternalID: "group:GROUP_ID"}); !domain.IsMissing(err) {
		t.Fatalf("NapCat should only use numeric QQ IDs: %v", err)
	}
}

func TestQQBotChatAvatarRejectsMissingOrUntrustedURLs(t *testing.T) {
	for _, response := range []string{`{}`, `{"code":40184001}`, `{"avatar":"https://qlogo.cn.example.test/private"}`, `{"avatar":"http://qlogo.cn/image"}`} {
		client := &http.Client{Transport: avatarTransport(func(r *http.Request) (*http.Response, error) {
			if r.URL.String() != "https://bot.example.test/v2/users/USER_01/info" {
				t.Fatalf("profile caused unexpected request to %s", r.URL)
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(response))}, nil
		})}
		_, err := qqAvatarBot(client).chatAvatar(t.Context(), domain.Conversation{Kind: "private", ExternalID: "private:USER_01"})
		if err == nil || !strings.Contains(response, "avatar") && !domain.IsMissing(err) {
			t.Fatalf("expected fallback for %s, got %v", response, err)
		}
	}
}
