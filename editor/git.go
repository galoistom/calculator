//go:build !js || !wasm

package editor

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	gitCommandTimeout = 10 * time.Second
	gitNetworkTimeout = 30 * time.Second
)

// ErrGitUnsupported is returned when git execution is unavailable on the current platform.
var ErrGitUnsupported = errors.New("editor: git unavailable on this platform")

// GitFileEntry represents a single changed or untracked file in git status.
type GitFileEntry struct {
	Path      string
	OrigPath  string // non-empty for renames/copies
	Status    string // human label: modified, new file, deleted, renamed, untracked, unmerged
	Section   string // "staged", "unstaged", "untracked"
	IndexCode byte
	WorkCode  byte
}

// GitCommitEntry represents a single commit line from git log.
type GitCommitEntry struct {
	Hash    string
	Summary string
}

// GitStatusInfo holds parsed repository status for the Magit-style status buffer.
type GitStatusInfo struct {
	RepoRoot  string
	Branch    string
	Upstream  string
	HeadLine  string
	Ahead     int
	Behind    int
	Untracked []GitFileEntry
	Unstaged  []GitFileEntry
	Staged    []GitFileEntry
	Recent    []GitCommitEntry
}

func runGit(dir string, timeout time.Duration, args ...string) (string, string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.String(), stderr.String(), err
}

func gitErr(stderr string, err error) error {
	msg := strings.TrimSpace(stderr)
	if msg != "" {
		return errors.New(msg)
	}
	return err
}

// GitRepoRoot returns the top-level git repository directory containing dir.
func GitRepoRoot(dir string) (string, error) {
	if dir == "" {
		if wd, err := os.Getwd(); err == nil {
			dir = wd
		}
	}
	out, stderr, err := runGit(dir, gitCommandTimeout, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", gitErr(stderr, err)
	}
	return strings.TrimSpace(out), nil
}

func gitCodeLabel(code byte) string {
	switch code {
	case 'M':
		return "modified"
	case 'A':
		return "new file"
	case 'D':
		return "deleted"
	case 'R':
		return "renamed"
	case 'C':
		return "copied"
	case 'T':
		return "typechange"
	case 'U':
		return "unmerged"
	default:
		return "changed"
	}
}

// GitStatus collects branch, staged, unstaged, untracked, and recent commit info for repoDir.
func GitStatus(repoDir string) (*GitStatusInfo, error) {
	root, err := GitRepoRoot(repoDir)
	if err != nil {
		return nil, err
	}
	out, stderr, err := runGit(root, gitCommandTimeout, "status", "--porcelain=v2", "--branch", "-uall")
	if err != nil {
		return nil, gitErr(stderr, err)
	}

	info := &GitStatusInfo{RepoRoot: root}
	for _, line := range strings.Split(strings.TrimRight(out, "\r\n"), "\n") {
		if line == "" {
			continue
		}
		switch {
		case strings.HasPrefix(line, "# branch.head "):
			info.Branch = strings.TrimPrefix(line, "# branch.head ")
		case strings.HasPrefix(line, "# branch.upstream "):
			info.Upstream = strings.TrimPrefix(line, "# branch.upstream ")
		case strings.HasPrefix(line, "# branch.ab "):
			parts := strings.Fields(strings.TrimPrefix(line, "# branch.ab "))
			for _, p := range parts {
				if strings.HasPrefix(p, "+") {
					info.Ahead, _ = strconv.Atoi(p[1:])
				} else if strings.HasPrefix(p, "-") {
					info.Behind, _ = strconv.Atoi(p[1:])
				}
			}
		case strings.HasPrefix(line, "? "):
			p := strings.TrimPrefix(line, "? ")
			info.Untracked = append(info.Untracked, GitFileEntry{
				Path:    p,
				Status:  "untracked",
				Section: "untracked",
			})
		case strings.HasPrefix(line, "1 "):
			// 1 <XY> <sub> <mH> <mI> <mW> <hH> <hI> <path>
			fields := strings.SplitN(line, " ", 9)
			if len(fields) < 9 {
				continue
			}
			xy := fields[1]
			p := fields[8]
			if len(xy) >= 2 {
				if xy[0] != '.' {
					info.Staged = append(info.Staged, GitFileEntry{
						Path:      p,
						Status:    gitCodeLabel(xy[0]),
						Section:   "staged",
						IndexCode: xy[0],
						WorkCode:  xy[1],
					})
				}
				if xy[1] != '.' {
					info.Unstaged = append(info.Unstaged, GitFileEntry{
						Path:      p,
						Status:    gitCodeLabel(xy[1]),
						Section:   "unstaged",
						IndexCode: xy[0],
						WorkCode:  xy[1],
					})
				}
			}
		case strings.HasPrefix(line, "2 "):
			// 2 <XY> <sub> <mH> <mI> <mW> <hH> <hI> <X><score> <path>\t<origPath>
			fields := strings.SplitN(line, " ", 10)
			if len(fields) < 10 {
				continue
			}
			xy := fields[1]
			paths := strings.SplitN(fields[9], "\t", 2)
			p := paths[0]
			orig := ""
			if len(paths) == 2 {
				orig = paths[1]
			}
			if len(xy) >= 2 {
				if xy[0] != '.' {
					info.Staged = append(info.Staged, GitFileEntry{
						Path:      p,
						OrigPath:  orig,
						Status:    gitCodeLabel(xy[0]),
						Section:   "staged",
						IndexCode: xy[0],
						WorkCode:  xy[1],
					})
				}
				if xy[1] != '.' {
					info.Unstaged = append(info.Unstaged, GitFileEntry{
						Path:      p,
						OrigPath:  orig,
						Status:    gitCodeLabel(xy[1]),
						Section:   "unstaged",
						IndexCode: xy[0],
						WorkCode:  xy[1],
					})
				}
			}
		case strings.HasPrefix(line, "u "):
			// u <XY> <sub> <m1> <m2> <m3> <mW> <h1> <h2> <h3> <path>
			fields := strings.SplitN(line, " ", 11)
			if len(fields) < 11 {
				continue
			}
			info.Unstaged = append(info.Unstaged, GitFileEntry{
				Path:    fields[10],
				Status:  "unmerged",
				Section: "unstaged",
			})
		}
	}

	if logOut, _, logErr := runGit(root, gitCommandTimeout, "log", "-n", "10", "--oneline", "--decorate"); logErr == nil {
		for _, l := range strings.Split(strings.TrimSpace(logOut), "\n") {
			if l == "" {
				continue
			}
			parts := strings.SplitN(l, " ", 2)
			hash := parts[0]
			summary := ""
			if len(parts) == 2 {
				summary = parts[1]
			}
			if info.HeadLine == "" {
				info.HeadLine = l
			}
			info.Recent = append(info.Recent, GitCommitEntry{Hash: hash, Summary: summary})
		}
	}

	return info, nil
}

// GitStageFile stages path relative to root.
func GitStageFile(root, path string) error {
	_, stderr, err := runGit(root, gitCommandTimeout, "add", "--", path)
	if err != nil {
		return gitErr(stderr, err)
	}
	return nil
}

// GitStageAll stages all tracked and untracked changes in root.
func GitStageAll(root string) error {
	_, stderr, err := runGit(root, gitCommandTimeout, "add", "-A")
	if err != nil {
		return gitErr(stderr, err)
	}
	return nil
}

// GitUnstageFile unstages path relative to root.
func GitUnstageFile(root, path string) error {
	_, stderr, err := runGit(root, gitCommandTimeout, "restore", "--staged", "--", path)
	if err != nil {
		// Fallback for older git or initial unborn HEAD.
		_, stderr2, err2 := runGit(root, gitCommandTimeout, "reset", "HEAD", "--", path)
		if err2 != nil {
			if _, stderr3, err3 := runGit(root, gitCommandTimeout, "rm", "--cached", "-r", "--", path); err3 == nil {
				return nil
			} else {
				_ = stderr3
			}
			return gitErr(stderr2, err2)
		}
		_ = stderr
	}
	return nil
}

// GitUnstageAll unstages all staged changes in root.
func GitUnstageAll(root string) error {
	_, stderr, err := runGit(root, gitCommandTimeout, "reset", "HEAD")
	if err != nil {
		return gitErr(stderr, err)
	}
	return nil
}

// GitDiscardFile discards unstaged changes or removes an untracked file.
func GitDiscardFile(root, path string, untracked bool) error {
	if untracked {
		target := filepath.Join(root, filepath.FromSlash(path))
		return os.RemoveAll(target)
	}
	_, stderr, err := runGit(root, gitCommandTimeout, "checkout", "--", path)
	if err != nil {
		return gitErr(stderr, err)
	}
	return nil
}

// GitCommit creates a commit with msg in root.
func GitCommit(root, msg string) (string, error) {
	msg = strings.TrimSpace(msg)
	if msg == "" {
		return "", errors.New("empty commit message")
	}
	out, stderr, err := runGit(root, gitCommandTimeout, "commit", "-m", msg)
	if err != nil {
		return "", gitErr(stderr, err)
	}
	return strings.TrimSpace(out), nil
}

// GitCommitAmend amends the last commit in root (uses --no-edit when msg is empty).
func GitCommitAmend(root, msg string) (string, error) {
	msg = strings.TrimSpace(msg)
	var out, stderr string
	var err error
	if msg == "" {
		out, stderr, err = runGit(root, gitCommandTimeout, "commit", "--amend", "--no-edit")
	} else {
		out, stderr, err = runGit(root, gitCommandTimeout, "commit", "--amend", "-m", msg)
	}
	if err != nil {
		return "", gitErr(stderr, err)
	}
	return strings.TrimSpace(out), nil
}

// GitDiff returns unified diff for path (or whole repo when path == "").
func GitDiff(root, path string, staged bool) (string, error) {
	args := []string{"diff", "--no-color"}
	if staged {
		args = append(args, "--cached")
	}
	if path != "" {
		args = append(args, "--", path)
	}
	out, stderr, err := runGit(root, gitCommandTimeout, args...)
	if err != nil {
		return "", gitErr(stderr, err)
	}
	return out, nil
}

// GitShow returns commit details and patch for hash.
func GitShow(root, hash string) (string, error) {
	out, stderr, err := runGit(root, gitCommandTimeout, "show", "--no-color", "--stat", "--patch", hash)
	if err != nil {
		return "", gitErr(stderr, err)
	}
	return out, nil
}

// GitLog returns formatted commit log lines.
func GitLog(root string, limit int) (string, error) {
	if limit <= 0 {
		limit = 100
	}
	out, stderr, err := runGit(root, gitCommandTimeout, "log", fmt.Sprintf("-n%d", limit), "--oneline", "--decorate")
	if err != nil {
		return "", gitErr(stderr, err)
	}
	return out, nil
}

// GitBranches returns local branch names.
func GitBranches(root string) ([]string, error) {
	out, stderr, err := runGit(root, gitCommandTimeout, "branch", "--format=%(refname:short)")
	if err != nil {
		return nil, gitErr(stderr, err)
	}
	var branches []string
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			branches = append(branches, line)
		}
	}
	return branches, nil
}

// GitCheckout switches to branch (creating it with -b if create is true).
func GitCheckout(root, branch string, create bool) (string, error) {
	args := []string{"checkout"}
	if create {
		args = append(args, "-b")
	}
	args = append(args, branch)
	out, stderr, err := runGit(root, gitCommandTimeout, args...)
	if err != nil {
		return "", gitErr(stderr, err)
	}
	res := strings.TrimSpace(out)
	if res == "" {
		res = strings.TrimSpace(stderr)
	}
	return res, nil
}

// GitPull runs git pull in root.
func GitPull(root string) (string, error) {
	out, stderr, err := runGit(root, gitNetworkTimeout, "pull")
	if err != nil {
		return "", gitErr(stderr, err)
	}
	res := strings.TrimSpace(out)
	if res == "" {
		res = strings.TrimSpace(stderr)
	}
	return res, nil
}

// GitPush runs git push in root.
func GitPush(root string) (string, error) {
	out, stderr, err := runGit(root, gitNetworkTimeout, "push")
	if err != nil {
		return "", gitErr(stderr, err)
	}
	res := strings.TrimSpace(out)
	if res == "" {
		res = strings.TrimSpace(stderr)
	}
	return res, nil
}
