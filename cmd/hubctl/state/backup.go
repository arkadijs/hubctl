package state

import (
	"fmt"
	"os"

	"github.com/arkadijs/hubctl/cmd/hubctl/storage"
)

// BackupLocalStateFiles copies every existing local state file byte-for-byte (so gzip/encryption
// are preserved and the copy stays readable by the tool that wrote it) to `<file>.v1.bak`.
// An already existing `.v1.bak` is never overwritten: it holds the original v1 content.
// Remote (s3/gs/az) files are not touched. Returns the backup paths that now exist.
func BackupLocalStateFiles(files *storage.Files) ([]string, error) {
	var backups []string
	for _, f := range files.Files {
		if f.Kind != "fs" || !f.Exist {
			continue
		}
		bak := f.Path + ".v1.bak"
		if _, err := os.Stat(bak); err == nil {
			backups = append(backups, bak)
			continue
		}
		raw, err := os.ReadFile(f.Path)
		if err != nil {
			return backups, fmt.Errorf("unable to read `%s` for backup: %w", f.Path, err)
		}
		if err := os.WriteFile(bak, raw, 0600); err != nil {
			return backups, fmt.Errorf("unable to write backup `%s`: %w", bak, err)
		}
		backups = append(backups, bak)
	}
	return backups, nil
}
