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
		modifiedSec: stat.Mtimespec.Sec, modifiedN: stat.Mtimespec.Nsec,
		changeSec: stat.Ctimespec.Sec, changeN: stat.Ctimespec.Nsec,
	}, true
}
