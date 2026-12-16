//go:build !linux || !(amd64 || arm64)

package archiveops

// renameNoReplace isn't available here: renameDirNoReplace checks and renames.
func renameNoReplace(src, dst string) error { return errNoRenameat2 }
