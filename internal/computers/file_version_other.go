//go:build !darwin && !linux

package computers

import "os"

func fileVersionIdentity(os.FileInfo) (fileVersionKey, bool) {
	return fileVersionKey{}, false
}
