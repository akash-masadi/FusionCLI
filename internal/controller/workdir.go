package controller

import (
	"errors"
	"os"
	"path/filepath"

	"fusion/internal/provider"
)

// workerDir returns the directory a worker runs in.
//   - native-readonly: the project root itself.
//   - isolated: a fresh private temp directory containing only the packet files
//     (so a worker that can read its cwd sees nothing beyond the packet there).
func workerDir(p *Prepared) (string, func(), error) {
	if p.Request.Profile == provider.NativeReadOnly {
		return p.Packet.Root, func() {}, nil
	}
	if p.Request.Profile == provider.Write {
		if p.Request.WorkDir == "" {
			return "", func() {}, errors.New("write profile requires a worktree directory")
		}
		return p.Request.WorkDir, func() {}, nil
	}
	dir, err := os.MkdirTemp("", "fusion-snapshot-")
	if err != nil {
		return "", func() {}, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	if err := os.Chmod(dir, 0o700); err != nil {
		cleanup()
		return "", func() {}, err
	}
	for _, f := range p.Packet.Files {
		dst := filepath.Join(dir, filepath.FromSlash(f.Path))
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			cleanup()
			return "", func() {}, err
		}
		if err := os.WriteFile(dst, []byte(f.Content), 0o600); err != nil {
			cleanup()
			return "", func() {}, err
		}
	}
	return dir, cleanup, nil
}
