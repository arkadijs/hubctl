// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package manifest

import (
	"os"
	"path/filepath"
)

// ResolveFromStackDir resolves `meta.fromStack` declared in manifestFilename.
//
// The path is relative to the directory of the declaring manifest. For backward
// compatibility (pre-v2 hubctl resolved it against the current directory), when
// `<manifest dir>/<fromStack>/hub.yaml` does not exist but `<cwd>/<fromStack>/hub.yaml` does,
// the cwd-relative path is used and legacy is true so callers can print a deprecation warning.
//
// dir is a path usable from the current directory; declared is the same location expressed
// relative to the declaring manifest directory (what component `source.dir` rebasing needs).
// Absolute paths and manifests located in the current directory are returned unchanged.
func ResolveFromStackDir(manifestFilename, fromStack string) (dir, declared string, legacy bool) {
	if filepath.IsAbs(fromStack) {
		return fromStack, fromStack, false
	}
	base := filepath.Dir(manifestFilename)
	byManifest := filepath.Join(base, fromStack)
	if filepath.Clean(base) == "." || hasStackManifest(byManifest) {
		return byManifest, fromStack, false
	}
	if hasStackManifest(fromStack) {
		rel, err := filepath.Rel(base, fromStack)
		if err != nil {
			rel = fromStack
		}
		return fromStack, rel, true
	}
	// neither exists - let the caller report the error against the manifest-relative path
	return byManifest, fromStack, false
}

func hasStackManifest(dir string) bool {
	st, err := os.Stat(filepath.Join(dir, "hub.yaml"))
	return err == nil && !st.IsDir()
}
