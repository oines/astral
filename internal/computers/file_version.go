package computers

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/oines/astral/internal/domain"
)

const recentFileVersions = 256
const fileVersionSettleTime = 2 * time.Second

type fileVersionKey struct {
	dev, inode             uint64
	size                   int64
	modifiedSec, modifiedN int64
	changeSec, changeN     int64
}

// Desktop references name an original, not an uploaded snapshot. Compare
// its filesystem identity in constant time even for multi-gigabyte files.
const originalVersionPrefix = "stat:"

func originalVersion(info os.FileInfo) string {
	key, ok := fileVersionIdentity(info)
	if !ok {
		key = fileVersionKey{size: info.Size(), modifiedSec: info.ModTime().Unix(), modifiedN: int64(info.ModTime().Nanosecond())}
	}
	return fmt.Sprintf(originalVersionPrefix+"%x:%x:%x:%x:%x:%x:%x",
		key.dev, key.inode, key.size, key.modifiedSec, key.modifiedN, key.changeSec, key.changeN)
}

func (k fileVersionKey) settledAt(now time.Time) bool {
	// On a coarse filesystem, an equal-length write in the current timestamp
	// tick may leave both times unchanged. Bypass the cache until both settle.
	return now.Sub(time.Unix(k.modifiedSec, k.modifiedN)) >= fileVersionSettleTime &&
		now.Sub(time.Unix(k.changeSec, k.changeN)) >= fileVersionSettleTime
}

func cacheableFileVersion(info os.FileInfo) (fileVersionKey, bool) {
	key, supported := fileVersionIdentity(info)
	return key, supported && key.settledAt(time.Now())
}

type fileVersionEntry struct {
	key     fileVersionKey
	version string
}

type fileVersions struct {
	mu      sync.Mutex
	entries map[fileVersionKey]*list.Element
	recent  list.List
}

func (v *fileVersions) find(key fileVersionKey) string {
	v.mu.Lock()
	defer v.mu.Unlock()
	if entry := v.entries[key]; entry != nil {
		v.recent.MoveToFront(entry)
		return entry.Value.(fileVersionEntry).version
	}
	return ""
}

func (v *fileVersions) record(key fileVersionKey, version string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if entry := v.entries[key]; entry != nil {
		v.recent.MoveToFront(entry)
		return
	}
	if v.entries == nil {
		v.entries = make(map[fileVersionKey]*list.Element)
	}
	if len(v.entries) >= recentFileVersions {
		oldest := v.recent.Back()
		delete(v.entries, oldest.Value.(fileVersionEntry).key)
		v.recent.Remove(oldest)
	}
	v.entries[key] = v.recent.PushFront(fileVersionEntry{key, version})
}

func sameFileVersion(before, after os.FileInfo) bool {
	if !os.SameFile(before, after) || before.Size() != after.Size() {
		return false
	}
	first, supported := fileVersionIdentity(before)
	if !supported {
		return before.ModTime().Equal(after.ModTime())
	}
	last, supported := fileVersionIdentity(after)
	return supported && first == last
}

func (v *fileVersions) version(ctx context.Context, file *os.File, stat os.FileInfo) (string, error) {
	key, cacheable := cacheableFileVersion(stat)
	if cacheable {
		if version := v.find(key); version != "" {
			return version, nil
		}
	}
	hash := sha256.New()
	if _, err := copyContext(ctx, hash, file); err != nil {
		return "", err
	}
	after, err := file.Stat()
	if err != nil || !sameFileVersion(stat, after) {
		return "", domain.Conflict("source file version changed")
	}
	version := hex.EncodeToString(hash.Sum(nil))
	if cacheable {
		v.record(key, version)
	}
	return version, nil
}
