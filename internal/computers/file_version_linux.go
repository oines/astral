package computers

import (
	"os"
	"syscall"
)

func fileVersionIdentity(info os.FileInfo) (fileVersionKey, bool) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fileVersionKey{}, false
	}
	return fileVersionKey{
		dev: uint64(stat.Dev), inode: stat.Ino, size: info.Size(),
		modifiedSec: int64(stat.Mtim.Sec), modifiedN: int64(stat.Mtim.Nsec),
		changeSec: int64(stat.Ctim.Sec), changeN: int64(stat.Ctim.Nsec),
	}, true
}
