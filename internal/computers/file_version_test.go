//go:build darwin || linux

package computers

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFileVersionRequiresBothTimestampsToSettle(t *testing.T) {
	now := time.Date(2026, 12, 3, 0, 0, 10, 0, time.UTC)
	boundary := now.Add(-fileVersionSettleTime)
	for _, tc := range []struct {
		name      string
		modified  time.Time
		changed   time.Time
		cacheable bool
	}{
		{"both settled", boundary, boundary, true},
		{"recent modification", boundary.Add(time.Nanosecond), boundary, false},
		{"recent change", boundary, boundary.Add(time.Nanosecond), false},
		{"future timestamp", now.Add(time.Second), boundary, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			key := fileVersionKey{modifiedSec: tc.modified.Unix(), modifiedN: int64(tc.modified.Nanosecond()),
				changeSec: tc.changed.Unix(), changeN: int64(tc.changed.Nanosecond())}
			if got := key.settledAt(now); got != tc.cacheable {
				t.Fatalf("cacheable = %v, want %v", got, tc.cacheable)
			}
		})
	}
}

// Deliberately keep the fixture timestamp recent even on slow test workers.
func writeUnsettledVersionFixture(t *testing.T, path string, data []byte) (os.FileInfo, fileVersionKey) {
	t.Helper()
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(time.Minute)
	if err := os.Chtimes(path, future, future); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	key, ok := fileVersionIdentity(info)
	if !ok {
		t.Fatal("missing native file identity")
	}
	return info, key
}

func TestFileDigestBypassesStatCacheUntilSettled(t *testing.T) {
	path := filepath.Join(t.TempDir(), "snapshot")
	data := []byte("current file contents")
	stat, key := writeUnsettledVersionFixture(t, path, data)
	version := func(cache *fileVersions) string {
		t.Helper()
		file, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		got, err := cache.version(t.Context(), file, stat)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	var cache fileVersions
	if got := version(&cache); got != fileDigest(data) || cache.find(key) != "" {
		t.Fatal("an unsettled version was stored in the stat cache")
	}
	cache.record(key, fileDigest([]byte("earlier file contents")))
	if got := version(&cache); got != fileDigest(data) {
		t.Fatal("an unsettled version was read from the stat cache")
	}
}

func TestSkillDiscoveryBypassesStatCacheUntilSettled(t *testing.T) {
	path := filepath.Join(t.TempDir(), "SKILL.md")
	data := []byte("---\nname: current\ndescription: Current instructions\n---\n")
	_, key := writeUnsettledVersionFixture(t, path, data)
	managed := &managedSkills{}
	scanner := &environmentScanner{ctx: t.Context(), managed: managed}
	if _, _, err := scanner.readSkill(path, "workspace"); err != nil {
		t.Fatal(err)
	}
	if _, ok := managed.metadata.cachedFile(key); ok {
		t.Fatal("unsettled skill metadata was stored in the stat cache")
	}
	managed.metadata.rememberFile(key, discoveredSkillMetadata{name: "earlier", description: "Earlier instructions", digest: "earlier-digest"})
	got, _, err := scanner.readSkill(path, "workspace")
	if err != nil || got.Name != "current" || got.Description != "Current instructions" || got.SHA256 != fileDigest(data) {
		t.Fatalf("discovery used unsettled cached metadata: %+v, %v", got, err)
	}
}
