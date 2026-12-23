package editor

import (
	"bytes"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

const (
	defaultMaxProjectFiles   = 10000
	defaultMaxProjectMatches = 500
	maxProjectSearchFileSize = 2 * 1024 * 1024 // 2 MB
	projectBinarySniffBytes  = 1024
)

// DefaultProjectMarkers lists common project root markers in priority order.
var DefaultProjectMarkers = []string{
	"go.work",
	"go.mod",
	".git",
	"package.json",
	"Cargo.toml",
	"pyproject.toml",
}

var alwaysSkipProjectDirs = map[string]bool{
	".git":         true,
	"node_modules": true,
	".cache":       true,
	"dist":         true,
	"target":       true,
	"__pycache__":  true,
}

// ProjectMatch represents a single text search hit in a project file.
type ProjectMatch struct {
	RelPath string
	AbsPath string
	Line    int // 1-based
	Col     int // 1-based rune column
	Text    string
}

type gitignoreRule struct {
	baseDir  string // slash-separated relative dir from project root ("" for root)
	pattern  string // normalized pattern without leading/trailing flags
	negate   bool
	dirOnly  bool
	anchored bool // true if pattern contained '/' (other than trailing '/')
	re       *regexp.Regexp
}

type gitignoreMatcher struct {
	rules []gitignoreRule
}

func (m *gitignoreMatcher) addFile(baseDir, filePath string) {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return
	}
	m.addContent(baseDir, string(data))
}

func (m *gitignoreMatcher) addContent(baseDir, content string) {
	baseDir = strings.Trim(strings.ReplaceAll(baseDir, "\\", "/"), "/")
	if baseDir == "." {
		baseDir = ""
	}
	for _, rawLine := range strings.Split(content, "\n") {
		rule, ok := parseGitignoreLine(baseDir, rawLine)
		if ok {
			m.rules = append(m.rules, rule)
		}
	}
}

func parseGitignoreLine(baseDir, rawLine string) (gitignoreRule, bool) {
	line := strings.TrimSuffix(rawLine, "\r")
	// Trim trailing unescaped spaces.
	for len(line) > 0 && line[len(line)-1] == ' ' {
		if len(line) >= 2 && line[len(line)-2] == '\\' {
			break
		}
		line = line[:len(line)-1]
	}
	if line == "" {
		return gitignoreRule{}, false
	}
	// Skip comments (unless escaped with \#).
	if strings.HasPrefix(line, "#") {
		return gitignoreRule{}, false
	}
	var negate bool
	if strings.HasPrefix(line, "!") {
		negate = true
		line = line[1:]
		if line == "" {
			return gitignoreRule{}, false
		}
	} else if strings.HasPrefix(line, `\#`) || strings.HasPrefix(line, `\!`) {
		line = line[1:]
	}

	var dirOnly bool
	if strings.HasSuffix(line, "/") {
		dirOnly = true
		line = strings.TrimRight(line, "/")
		if line == "" {
			return gitignoreRule{}, false
		}
	}

	var anchored bool
	if strings.HasPrefix(line, "/") {
		anchored = true
		line = strings.TrimLeft(line, "/")
		if line == "" {
			return gitignoreRule{}, false
		}
	} else if strings.Contains(line, "/") {
		anchored = true
	}

	re, err := compileGitignoreGlob(line, anchored)
	if err != nil {
		return gitignoreRule{}, false
	}

	return gitignoreRule{
		baseDir:  baseDir,
		pattern:  line,
		negate:   negate,
		dirOnly:  dirOnly,
		anchored: anchored,
		re:       re,
	}, true
}

func compileGitignoreGlob(pattern string, anchored bool) (*regexp.Regexp, error) {
	var b strings.Builder
	b.WriteString("^")
	if !anchored {
		b.WriteString("(?:.*/)?")
	}
	for i := 0; i < len(pattern); i++ {
		c := pattern[i]
		switch c {
		case '\\':
			if i+1 < len(pattern) {
				i++
				b.WriteString(regexp.QuoteMeta(string(pattern[i])))
			} else {
				b.WriteString(`\\`)
			}
		case '*':
			if i+1 < len(pattern) && pattern[i+1] == '*' {
				// Consume consecutive '*'.
				for i+1 < len(pattern) && pattern[i+1] == '*' {
					i++
				}
				if i+1 < len(pattern) && pattern[i+1] == '/' {
					// "**/" matches zero or more directories.
					i++
					b.WriteString("(?:.*/)?")
				} else {
					b.WriteString(".*")
				}
			} else {
				b.WriteString("[^/]*")
			}
		case '?':
			b.WriteString("[^/]")
		case '[':
			j := i + 1
			if j < len(pattern) && (pattern[j] == '!' || pattern[j] == '^') {
				j++
			}
			if j < len(pattern) && pattern[j] == ']' {
				j++
			}
			for j < len(pattern) && pattern[j] != ']' {
				if pattern[j] == '\\' && j+1 < len(pattern) {
					j += 2
					continue
				}
				j++
			}
			if j >= len(pattern) {
				b.WriteString(`\[`)
				continue
			}
			cls := pattern[i+1 : j]
			b.WriteByte('[')
			if strings.HasPrefix(cls, "!") {
				b.WriteByte('^')
				cls = cls[1:]
			}
			b.WriteString(cls)
			b.WriteByte(']')
			i = j
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	b.WriteString("$")
	return regexp.Compile(b.String())
}

func (m *gitignoreMatcher) isIgnored(relPath string, isDir bool) bool {
	relPath = strings.Trim(strings.ReplaceAll(relPath, "\\", "/"), "/")
	if relPath == "" || relPath == "." {
		return false
	}
	ignored := false
	for _, r := range m.rules {
		if r.dirOnly && !isDir {
			continue
		}
		target := relPath
		if r.baseDir != "" {
			prefix := r.baseDir + "/"
			if !strings.HasPrefix(relPath, prefix) {
				continue
			}
			target = relPath[len(prefix):]
		}
		if r.re.MatchString(target) {
			ignored = !r.negate
		}
	}
	return ignored
}

// ListProjectFiles walks root and returns sorted slash-separated relative file paths,
// respecting .gitignore files (root and nested) and always skipping common build/cache dirs.
func ListProjectFiles(root string, maxFiles int) ([]string, error) {
	if root == "" {
		wd, err := os.Getwd()
		if err != nil {
			return nil, err
		}
		root = wd
	}
	root = filepath.Clean(root)
	if maxFiles <= 0 {
		maxFiles = defaultMaxProjectFiles
	}

	matcher := &gitignoreMatcher{}
	var files []string
	limitReached := false

	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if limitReached {
			return filepath.SkipAll
		}
		if p == root {
			matcher.addFile("", filepath.Join(root, ".gitignore"))
			return nil
		}
		relOS, err := filepath.Rel(root, p)
		if err != nil {
			return nil
		}
		rel := filepath.ToSlash(relOS)
		name := d.Name()

		if d.IsDir() {
			if alwaysSkipProjectDirs[name] {
				return filepath.SkipDir
			}
			if matcher.isIgnored(rel, true) {
				return filepath.SkipDir
			}
			matcher.addFile(rel, filepath.Join(p, ".gitignore"))
			return nil
		}

		// Skip .gitignore? Keep it listed as a project file unless explicitly ignored.
		if matcher.isIgnored(rel, false) {
			return nil
		}
		files = append(files, rel)
		if len(files) >= maxFiles {
			limitReached = true
			return filepath.SkipAll
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	return files, nil
}

// SearchProjectFiles searches non-binary project files under root for query
// (literal smart-case or Go regexp). Binary files (NUL in first 1KB) and files
// larger than 2MB are skipped.
func SearchProjectFiles(root, query string, useRegexp bool, maxMatches int) ([]ProjectMatch, error) {
	if query == "" {
		return nil, nil
	}
	if root == "" {
		wd, err := os.Getwd()
		if err != nil {
			return nil, err
		}
		root = wd
	}
	root = filepath.Clean(root)
	if maxMatches <= 0 {
		maxMatches = defaultMaxProjectMatches
	}

	var re *regexp.Regexp
	var err error
	if useRegexp {
		re, err = regexp.Compile(query)
		if err != nil {
			return nil, err
		}
	}
	foldCase := !useRegexp && strings.ToLower(query) == query
	lowerQuery := strings.ToLower(query)

	files, err := ListProjectFiles(root, defaultMaxProjectFiles)
	if err != nil {
		return nil, err
	}

	var matches []ProjectMatch
	for _, rel := range files {
		if len(matches) >= maxMatches {
			break
		}
		absPath := filepath.Join(root, filepath.FromSlash(rel))
		info, err := os.Stat(absPath)
		if err != nil || info.IsDir() || info.Size() > maxProjectSearchFileSize {
			continue
		}
		data, err := os.ReadFile(absPath)
		if err != nil {
			continue
		}
		sniffLen := len(data)
		if sniffLen > projectBinarySniffBytes {
			sniffLen = projectBinarySniffBytes
		}
		if bytes.IndexByte(data[:sniffLen], 0) >= 0 {
			continue
		}

		lines := strings.Split(string(data), "\n")
		for i, rawLine := range lines {
			if len(matches) >= maxMatches {
				break
			}
			line := strings.TrimSuffix(rawLine, "\r")
			idx := -1
			if useRegexp {
				loc := re.FindStringIndex(line)
				if loc != nil {
					idx = loc[0]
				}
			} else if foldCase {
				idx = strings.Index(strings.ToLower(line), lowerQuery)
			} else {
				idx = strings.Index(line, query)
			}
			if idx < 0 {
				continue
			}
			col := utf8.RuneCountInString(line[:idx]) + 1
			matches = append(matches, ProjectMatch{
				RelPath: rel,
				AbsPath: absPath,
				Line:    i + 1,
				Col:     col,
				Text:    line,
			})
		}
	}
	return matches, nil
}

// FilterFuzzyPaths ranks paths against query using case-insensitive fuzzy subsequence matching
// with bonuses for basename matches, path boundary starts, and consecutive characters.
func FilterFuzzyPaths(paths []string, query string, limit int) []string {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		if limit > 0 && len(paths) > limit {
			out := make([]string, limit)
			copy(out, paths[:limit])
			return out
		}
		out := make([]string, len(paths))
		copy(out, paths)
		return out
	}

	type scoredPath struct {
		path  string
		score int
	}
	qRunes := []rune(q)
	var scored []scoredPath
	for _, p := range paths {
		s, ok := fuzzyPathScore(p, q, qRunes)
		if ok {
			scored = append(scored, scoredPath{path: p, score: s})
		}
	}
	sort.Slice(scored, func(i, j int) bool {
		if scored[i].score != scored[j].score {
			return scored[i].score > scored[j].score
		}
		if len(scored[i].path) != len(scored[j].path) {
			return len(scored[i].path) < len(scored[j].path)
		}
		return scored[i].path < scored[j].path
	})
	if limit > 0 && len(scored) > limit {
		scored = scored[:limit]
	}
	out := make([]string, len(scored))
	for i, sp := range scored {
		out[i] = sp.path
	}
	return out
}

func fuzzyPathScore(p, lowerQuery string, qRunes []rune) (int, bool) {
	lower := strings.ToLower(p)
	base := strings.ToLower(path.Base(p))

	// Exact basename match gets highest priority.
	if base == lowerQuery {
		return 10000 - len(p), true
	}
	if strings.Contains(base, lowerQuery) {
		return 5000 - strings.Index(base, lowerQuery)*2 - len(p), true
	}
	if strings.Contains(lower, lowerQuery) {
		return 2000 - strings.Index(lower, lowerQuery) - len(p), true
	}

	// Subsequence match with boundary and consecutive bonuses.
	pRunes := []rune(lower)
	qi := 0
	score := 0
	consecutive := 0
	for pi, r := range pRunes {
		if qi < len(qRunes) && r == qRunes[qi] {
			score += 10
			if pi == 0 || isPathBoundary(pRunes[pi-1]) {
				score += 20
			}
			if consecutive > 0 {
				score += 15 * consecutive
			}
			consecutive++
			qi++
		} else {
			consecutive = 0
		}
	}
	if qi != len(qRunes) {
		return 0, false
	}
	return score - len(p), true
}

func isPathBoundary(r rune) bool {
	return r == '/' || r == '\\' || r == '_' || r == '-' || r == '.'
}
