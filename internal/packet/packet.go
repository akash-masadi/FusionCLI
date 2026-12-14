// Package packet builds bounded, previewable context packets from user-selected
// files. Everything in a packet is treated as untrusted data by receivers.
package packet

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
)

// Limits bound packet size.
type Limits struct {
	MaxFileBytes   int
	MaxPacketBytes int
}

// DefaultLimits are the documented caps.
var DefaultLimits = Limits{MaxFileBytes: 64 * 1024, MaxPacketBytes: 256 * 1024}

// File is one included file (or line range of it).
type File struct {
	Path      string `json:"path"`
	SHA256    string `json:"sha256"` // hash of the whole file on disk
	Size      int    `json:"size"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
	Content   string `json:"content"` // the included lines
}

// Omitted records a requested path that was not included, with the reason.
type Omitted struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// Packet is the frozen input given to a worker.
type Packet struct {
	Root        string    `json:"root"`
	Objective   string    `json:"objective"`
	Kind        string    `json:"kind"`
	Constraints []string  `json:"constraints,omitempty"`
	Facts       []string  `json:"facts,omitempty"`
	Diff        string    `json:"diff,omitempty"`
	Files       []File    `json:"files"`
	Omitted     []Omitted `json:"omitted,omitempty"`
	Digest      string    `json:"digest"`
	Bytes       int       `json:"bytes"`
}

// Request selects packet inputs. Paths may carry a line range: "src/a.go:10-40".
type Request struct {
	Root        string
	Paths       []string
	Objective   string
	Kind        string
	Constraints []string
	Facts       []string
	Diff        string
	Limits      Limits
	// Deny, if set, withholds additional relative paths (project policy).
	Deny func(rel string) bool
}

// ErrEmptyObjective is returned when no objective is supplied.
var ErrEmptyObjective = errors.New("objective must not be empty")

// Build validates and reads the requested files.
func Build(req Request) (*Packet, error) {
	if strings.TrimSpace(req.Objective) == "" {
		return nil, ErrEmptyObjective
	}
	if req.Limits == (Limits{}) {
		req.Limits = DefaultLimits
	}
	root, err := filepath.Abs(req.Root)
	if err != nil {
		return nil, err
	}
	root, err = filepath.EvalSymlinks(root) // the root itself may be reached via a link
	if err != nil {
		return nil, fmt.Errorf("resolve root: %w", err)
	}
	p := &Packet{Root: root, Objective: req.Objective, Kind: req.Kind, Constraints: req.Constraints, Facts: req.Facts}
	if p.Kind == "" {
		p.Kind = "review"
	}
	used := len(req.Objective)
	if req.Diff != "" {
		// size first: scanning a huge diff only to drop it would waste time
		if used+len(req.Diff) > req.Limits.MaxPacketBytes {
			p.Omitted = append(p.Omitted, Omitted{Path: "(diff)", Reason: fmt.Sprintf("diff too large (%d bytes); narrow it with --file or a smaller base", len(req.Diff))})
		} else if reason := ScanContent([]byte(req.Diff)); reason != "" {
			p.Omitted = append(p.Omitted, Omitted{Path: "(diff)", Reason: reason})
		} else {
			p.Diff = req.Diff
			used += len(req.Diff)
		}
	}
	inGit := isGitWorktree(root)
	seen := map[string]bool{}
	for _, raw := range req.Paths {
		rel, start, end, perr := parseSelector(raw)
		if perr != nil {
			p.Omitted = append(p.Omitted, Omitted{Path: raw, Reason: perr.Error()})
			continue
		}
		if req.Deny != nil && req.Deny(rel) {
			p.Omitted = append(p.Omitted, Omitted{Path: rel, Reason: "denied by project policy (fusion.toml deny_paths)"})
			continue
		}
		key := fmt.Sprintf("%s:%d-%d", rel, start, end)
		if seen[key] {
			continue
		}
		seen[key] = true
		f, reason := readSafe(root, rel, start, end, inGit, req.Limits.MaxFileBytes)
		if reason != "" {
			p.Omitted = append(p.Omitted, Omitted{Path: rel, Reason: reason})
			continue
		}
		if used+len(f.Content) > req.Limits.MaxPacketBytes {
			p.Omitted = append(p.Omitted, Omitted{Path: rel, Reason: "packet size cap reached"})
			continue
		}
		used += len(f.Content)
		p.Files = append(p.Files, f)
	}
	p.Bytes = used
	p.Digest = digest(p)
	return p, nil
}

// parseSelector splits "path[:start-end]" and validates the relative path.
func parseSelector(raw string) (string, int, int, error) {
	sel := strings.TrimSpace(raw)
	start, end := 0, 0
	if i := strings.LastIndex(sel, ":"); i > 0 {
		if a, b, ok := strings.Cut(sel[i+1:], "-"); ok {
			s, err1 := strconv.Atoi(a)
			e, err2 := strconv.Atoi(b)
			if err1 == nil && err2 == nil {
				if s < 1 || e < s {
					return "", 0, 0, errors.New("invalid line range")
				}
				start, end = s, e
				sel = sel[:i]
			}
		}
	}
	if sel == "" {
		return "", 0, 0, errors.New("empty path")
	}
	if filepath.IsAbs(sel) || strings.HasPrefix(sel, "~") {
		return "", 0, 0, errors.New("absolute paths are not allowed; use a path relative to the project root")
	}
	for _, part := range strings.Split(filepath.ToSlash(sel), "/") {
		if part == ".." {
			return "", 0, 0, errors.New("parent-directory traversal is not allowed")
		}
	}
	clean := path.Clean(filepath.ToSlash(sel))
	if clean == "." {
		return "", 0, 0, errors.New("empty path")
	}
	return clean, start, end, nil
}

// readSafe opens rel beneath root without following any symlink, applies the
// denylist, ignore rules and the content scanner, then reads the line range.
func readSafe(root, rel string, start, end int, inGit bool, maxFile int) (File, string) {
	if reason := DeniedName(rel); reason != "" {
		return File{}, reason
	}
	parts := strings.Split(rel, "/")
	cur := root
	for i, part := range parts {
		cur = filepath.Join(cur, part)
		fi, err := os.Lstat(cur)
		if err != nil {
			return File{}, "not found"
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return File{}, "symlinks are not followed"
		}
		last := i == len(parts)-1
		if !last && !fi.IsDir() {
			return File{}, "not found"
		}
		if last {
			if !fi.Mode().IsRegular() {
				return File{}, "not a regular file"
			}
			if st, ok := fi.Sys().(*syscall.Stat_t); ok && st.Nlink > 1 {
				return File{}, "hard-linked files are not included"
			}
		}
	}
	if inGit {
		ignored, err := gitIgnored(root, rel)
		if err != nil {
			return File{}, "cannot verify ignore status"
		}
		if ignored {
			return File{}, "ignored by git"
		}
	}
	fd, err := os.OpenFile(cur, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return File{}, "cannot open"
	}
	defer fd.Close()
	data, err := io.ReadAll(io.LimitReader(fd, int64(maxFile)*16+1))
	if err != nil {
		return File{}, "cannot read"
	}
	if len(data) > maxFile*16 {
		return File{}, "file too large"
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return File{}, "binary file"
	}
	if reason := ScanContent(data); reason != "" {
		return File{}, reason
	}
	sum := sha256.Sum256(data)
	content, s, e := selectLines(string(data), start, end)
	if len(content) > maxFile {
		return File{}, fmt.Sprintf("too large (%d bytes > %d); select a line range like %s:1-200", len(content), maxFile, rel)
	}
	return File{Path: rel, SHA256: hex.EncodeToString(sum[:]), Size: len(data), StartLine: s, EndLine: e, Content: content}, ""
}

func selectLines(s string, start, end int) (string, int, int) {
	lines := strings.SplitAfter(s, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	n := len(lines)
	if start == 0 {
		return s, 1, n
	}
	if start > n {
		return "", start, start - 1
	}
	if end > n {
		end = n
	}
	return strings.Join(lines[start-1:end], ""), start, end
}

func isGitWorktree(root string) bool {
	cmd := exec.Command("git", "-C", root, "rev-parse", "--is-inside-work-tree")
	out, err := cmd.Output()
	return err == nil && strings.TrimSpace(string(out)) == "true"
}

func gitIgnored(root, rel string) (bool, error) {
	cmd := exec.Command("git", "-C", root, "check-ignore", "-q", "--", rel)
	err := cmd.Run()
	if err == nil {
		return true, nil
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() == 1 {
		return false, nil
	}
	return false, err
}

func digest(p *Packet) string {
	type fileKey struct {
		Path       string
		SHA        string
		Start, End int
	}
	keys := make([]fileKey, 0, len(p.Files))
	for _, f := range p.Files {
		keys = append(keys, fileKey{f.Path, f.SHA256, f.StartLine, f.EndLine})
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i].Path < keys[j].Path })
	b, _ := json.Marshal(struct {
		Objective, Kind, Diff string
		Constraints, Facts    []string
		Files                 []fileKey
	}{p.Objective, p.Kind, p.Diff, p.Constraints, p.Facts, keys})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// FileByPath returns the included file with the given path.
func (p *Packet) FileByPath(rel string) (File, bool) {
	clean := path.Clean(filepath.ToSlash(rel))
	for _, f := range p.Files {
		if f.Path == clean {
			return f, true
		}
	}
	return File{}, false
}
