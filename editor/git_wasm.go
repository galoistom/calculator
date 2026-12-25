//go:build js && wasm

package editor

import "errors"

// ErrGitUnsupported is returned when git execution is unavailable on js/wasm.
var ErrGitUnsupported = errors.New("editor: git unavailable on js/wasm")

type GitFileEntry struct {
	Path      string
	OrigPath  string
	Status    string
	Section   string
	IndexCode byte
	WorkCode  byte
}

type GitCommitEntry struct {
	Hash    string
	Summary string
}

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

func GitRepoRoot(string) (string, error)               { return "", ErrGitUnsupported }
func GitStatus(string) (*GitStatusInfo, error)         { return nil, ErrGitUnsupported }
func GitStageFile(string, string) error                { return ErrGitUnsupported }
func GitStageAll(string) error                         { return ErrGitUnsupported }
func GitUnstageFile(string, string) error              { return ErrGitUnsupported }
func GitUnstageAll(string) error                       { return ErrGitUnsupported }
func GitDiscardFile(string, string, bool) error        { return ErrGitUnsupported }
func GitCommit(string, string) (string, error)         { return "", ErrGitUnsupported }
func GitCommitAmend(string, string) (string, error)    { return "", ErrGitUnsupported }
func GitDiff(string, string, bool) (string, error)     { return "", ErrGitUnsupported }
func GitShow(string, string) (string, error)           { return "", ErrGitUnsupported }
func GitLog(string, int) (string, error)               { return "", ErrGitUnsupported }
func GitBranches(string) ([]string, error)             { return nil, ErrGitUnsupported }
func GitCheckout(string, string, bool) (string, error) { return "", ErrGitUnsupported }
func GitPull(string) (string, error)                   { return "", ErrGitUnsupported }
func GitPush(string) (string, error)                   { return "", ErrGitUnsupported }
