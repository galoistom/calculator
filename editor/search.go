package editor

import (
	"bytes"
	"regexp"
	"regexp/syntax"
	"sort"
	"unicode"
	"unicode/utf8"
)

// SearchOptions configures literal, case-folded, regexp, and whole-word search.
type SearchOptions struct {
	CaseFold  bool
	Regexp    bool
	WholeWord bool
}

// SearchMatch represents a single match in a Buffer.
// Start and End are byte offsets [Start, End) in *Buffer.
// Line is the 0-based line number and Col is the 0-based UTF-8 rune column of Start.
type SearchMatch struct {
	Start int
	End   int
	Line  int
	Col   int
}

// OccurEntry represents a matching line produced by OccurLines.
type OccurEntry struct {
	Line    int
	Text    string
	Matches []SearchMatch
}

// FlashAlphabet is the exact kitty-qemacs Flash jump label order, prioritizing
// home-row keys first.
const FlashAlphabet = "asdghklqwertyuiopzxcvbnmfj"

// FlashLabel represents a single-key Flash jump target overlaid onto a visible match.
type FlashLabel struct {
	Label          rune
	Match          SearchMatch
	Line           int // 0-based buffer line where the label is drawn
	VisualCol      int // visual column on Line (accounting for wide runes and tabs)
	ReplaceByteCol int // byte offset relative to Line start of the rune overlaid by Label
}

type searchMatcher struct {
	opts           SearchOptions
	query          string
	queryBytes     []byte
	asciiFold      bool
	lowerASCII     []byte
	firstLo        byte
	firstHi        byte
	queryRunes     []rune
	re             *regexp.Regexp
	reProbePrev    *regexp.Regexp
	reProbeNext    *regexp.Regexp
	reProbeBoth    *regexp.Regexp
	hasStartAnchor bool
	hasEndAnchor   bool
}

func searchInspectAnchors(re *syntax.Regexp) (startAnchor, endAnchor bool) {
	if re == nil {
		return false, false
	}
	switch re.Op {
	case syntax.OpBeginLine, syntax.OpBeginText:
		startAnchor = true
	case syntax.OpEndLine, syntax.OpEndText:
		endAnchor = true
	case syntax.OpWordBoundary, syntax.OpNoWordBoundary:
		startAnchor = true
		endAnchor = true
	}
	for _, sub := range re.Sub {
		s, e := searchInspectAnchors(sub)
		startAnchor = startAnchor || s
		endAnchor = endAnchor || e
	}
	return startAnchor, endAnchor
}

func compileSearchMatcher(query string, opts SearchOptions) (*searchMatcher, error) {
	m := &searchMatcher{
		opts:  opts,
		query: query,
	}
	if opts.Regexp {
		prefix := "(?m)"
		if opts.CaseFold {
			prefix = "(?mi)"
		}
		pattern := prefix + query
		re, err := regexp.Compile(pattern)
		if err != nil {
			return nil, err
		}
		m.re = re
		if parsed, perr := syntax.Parse(pattern, syntax.Perl); perr == nil {
			m.hasStartAnchor, m.hasEndAnchor = searchInspectAnchors(parsed)
		} else {
			m.hasStartAnchor = true
			m.hasEndAnchor = true
		}
		if m.hasStartAnchor || m.hasEndAnchor {
			groupFlags := "m"
			if opts.CaseFold {
				groupFlags = "mi"
			}
			inner := "(?" + groupFlags + ":" + query + ")"
			if m.reProbePrev, err = regexp.Compile(`(?s:\A..)` + inner + `\z`); err != nil {
				return nil, err
			}
			if m.reProbeNext, err = regexp.Compile(`\A` + inner + `(?s:..\z)`); err != nil {
				return nil, err
			}
			if m.reProbeBoth, err = regexp.Compile(`(?s:\A..)` + inner + `(?s:..\z)`); err != nil {
				return nil, err
			}
		}
		return m, nil
	}
	if query == "" {
		return m, nil
	}
	m.queryBytes = []byte(query)
	if opts.CaseFold {
		allASCII := true
		for i := 0; i < len(query); i++ {
			if query[i] >= utf8.RuneSelf {
				allASCII = false
				break
			}
		}
		if allASCII {
			m.asciiFold = true
			m.lowerASCII = make([]byte, len(query))
			for i := 0; i < len(query); i++ {
				m.lowerASCII[i] = searchLowerASCII(query[i])
			}
			m.firstLo = m.lowerASCII[0]
			m.firstHi = m.firstLo
			if m.firstLo >= 'a' && m.firstLo <= 'z' {
				m.firstHi = m.firstLo - ('a' - 'A')
			}
		} else {
			m.queryRunes = []rune(query)
		}
	}
	return m, nil
}

func searchLowerASCII(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

func searchFoldEqualRune(a, b rune) bool {
	if a == b {
		return true
	}
	if a < utf8.RuneSelf && b < utf8.RuneSelf {
		return searchLowerASCII(byte(a)) == searchLowerASCII(byte(b))
	}
	if a < b {
		a, b = b, a
	}
	// Fast ASCII letter check when b is ASCII.
	if b < utf8.RuneSelf && a < utf8.RuneSelf {
		return searchLowerASCII(byte(a)) == searchLowerASCII(byte(b))
	}
	// Walk Unicode SimpleFold equivalence cycle starting at b.
	r := unicode.SimpleFold(b)
	for r != b {
		if r == a {
			return true
		}
		r = unicode.SimpleFold(r)
	}
	return false
}

func searchIsWordRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

func searchClamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func searchByteAt(buf *Buffer, offset int) (byte, bool) {
	if buf == nil || offset < 0 || offset >= buf.Len() {
		return 0, false
	}
	var scratch [1]byte
	raw := buf.ReadBytes(offset, 1, scratch[:0])
	if len(raw) == 0 {
		return 0, false
	}
	return raw[0], true
}

func searchRuneAt(buf *Buffer, offset int) (rune, int) {
	if buf == nil || offset < 0 || offset >= buf.Len() {
		return utf8.RuneError, 0
	}
	var scratch [utf8.UTFMax]byte
	raw := buf.ReadBytes(offset, utf8.UTFMax, scratch[:0])
	if len(raw) == 0 {
		return utf8.RuneError, 0
	}
	return utf8.DecodeRune(raw)
}

func searchPrevRune(buf *Buffer, offset int) (r rune, size int) {
	if buf == nil || offset <= 0 {
		return utf8.RuneError, 0
	}
	start := offset - utf8.UTFMax
	if start < 0 {
		start = 0
	}
	var scratch [utf8.UTFMax]byte
	raw := buf.ReadBytes(start, offset-start, scratch[:0])
	if len(raw) == 0 {
		return utf8.RuneError, 0
	}
	return utf8.DecodeLastRune(raw)
}

func searchNextRuneOffset(buf *Buffer, offset int) int {
	total := buf.Len()
	if offset >= total {
		return total
	}
	_, sz := searchRuneAt(buf, offset)
	if sz <= 0 {
		sz = 1
	}
	if offset+sz > total {
		return total
	}
	return offset + sz
}

func searchPrevRuneOffset(buf *Buffer, offset int) int {
	if offset <= 0 {
		return 0
	}
	_, sz := searchPrevRune(buf, offset)
	if sz <= 0 {
		sz = 1
	}
	if offset-sz < 0 {
		return 0
	}
	return offset - sz
}

func searchSnapRuneStart(buf *Buffer, offset int) int {
	total := buf.Len()
	offset = searchClamp(offset, 0, total)
	if offset == 0 || offset == total {
		return offset
	}
	for steps := 0; steps < utf8.UTFMax-1 && offset > 0; steps++ {
		b, ok := searchByteAt(buf, offset)
		if !ok || utf8.RuneStart(b) {
			break
		}
		offset--
	}
	return offset
}

func searchCheckWordBoundaries(buf *Buffer, start, end int) bool {
	if start > 0 {
		prevR, sz := searchPrevRune(buf, start)
		if sz > 0 && searchIsWordRune(prevR) {
			return false
		}
	}
	if end < buf.Len() {
		nextR, sz := searchRuneAt(buf, end)
		if sz > 0 && searchIsWordRune(nextR) {
			return false
		}
	}
	return true
}

func searchCheckWordBoundariesSlice(data []byte, start, end int, prevOutside rune, hasPrev bool, nextOutside rune, hasNext bool) bool {
	if start > 0 {
		r, _ := utf8.DecodeLastRune(data[:start])
		if searchIsWordRune(r) {
			return false
		}
	} else if hasPrev && searchIsWordRune(prevOutside) {
		return false
	}
	if end < len(data) {
		r, _ := utf8.DecodeRune(data[end:])
		if searchIsWordRune(r) {
			return false
		}
	} else if hasNext && searchIsWordRune(nextOutside) {
		return false
	}
	return true
}

// verifyRegexMatchInContext checks whether the exact match bytes still match m.re
// under the real preceding and/or following runes (protecting ^, \A, $, \z, \b, \B)
// using anchored probe regexps so the match cannot start on the prefix or spill into
// the suffix.
func (m *searchMatcher) verifyRegexMatchInContext(matchBytes []byte, prevR rune, hasPrev bool, nextR rune, hasNext bool) bool {
	needPrev := m.hasStartAnchor && hasPrev
	needNext := m.hasEndAnchor && hasNext
	if !needPrev && !needNext {
		return true
	}

	var prevBytes [utf8.UTFMax]byte
	var nextBytes [utf8.UTFMax]byte
	var probe []byte
	var probeRe *regexp.Regexp

	switch {
	case needPrev && needNext:
		pn := utf8.EncodeRune(prevBytes[:], prevR)
		nn := utf8.EncodeRune(nextBytes[:], nextR)
		probe = make([]byte, 0, 1+pn+len(matchBytes)+nn+1)
		probe = append(probe, 0)
		probe = append(probe, prevBytes[:pn]...)
		probe = append(probe, matchBytes...)
		probe = append(probe, nextBytes[:nn]...)
		probe = append(probe, 0)
		probeRe = m.reProbeBoth
	case needPrev:
		pn := utf8.EncodeRune(prevBytes[:], prevR)
		probe = make([]byte, 0, 1+pn+len(matchBytes))
		probe = append(probe, 0)
		probe = append(probe, prevBytes[:pn]...)
		probe = append(probe, matchBytes...)
		probeRe = m.reProbePrev
	default:
		nn := utf8.EncodeRune(nextBytes[:], nextR)
		probe = make([]byte, 0, len(matchBytes)+nn+1)
		probe = append(probe, matchBytes...)
		probe = append(probe, nextBytes[:nn]...)
		probe = append(probe, 0)
		probeRe = m.reProbeNext
	}
	return probeRe.Match(probe)
}

func (m *searchMatcher) verifyRegexBoundaryBuf(buf *Buffer, absStart, absEnd int) bool {
	total := buf.Len()
	var prevR, nextR rune
	var hasPrev, hasNext bool
	if m.hasStartAnchor && absStart > 0 {
		if r, sz := searchPrevRune(buf, absStart); sz > 0 {
			prevR, hasPrev = r, true
		}
	}
	if m.hasEndAnchor && absEnd < total {
		if r, sz := searchRuneAt(buf, absEnd); sz > 0 {
			nextR, hasNext = r, true
		}
	}
	if !hasPrev && !hasNext {
		return true
	}
	matchBytes := buf.ReadBytes(absStart, absEnd-absStart, nil)
	return m.verifyRegexMatchInContext(matchBytes, prevR, hasPrev, nextR, hasNext)
}

// findNextLiteralInSlice finds the first literal match starting at or after pos in data.
func (m *searchMatcher) findNextLiteralInSlice(data []byte, pos int) (start, end int, ok bool) {
	if pos < 0 {
		pos = 0
	}
	if pos > len(data) {
		return 0, 0, false
	}

	if !m.opts.CaseFold {
		idx := bytes.Index(data[pos:], m.queryBytes)
		if idx < 0 {
			return 0, 0, false
		}
		s := pos + idx
		return s, s + len(m.queryBytes), true
	}

	if m.asciiFold {
		qLen := len(m.lowerASCII)
		limit := len(data) - qLen
		if pos > limit {
			return 0, 0, false
		}
		if m.firstLo == m.firstHi {
			for pos <= limit {
				idx := bytes.IndexByte(data[pos:limit+1], m.firstLo)
				if idx < 0 {
					return 0, 0, false
				}
				i := pos + idx
				matched := true
				for k := 1; k < qLen; k++ {
					if searchLowerASCII(data[i+k]) != m.lowerASCII[k] {
						matched = false
						break
					}
				}
				if matched {
					return i, i + qLen, true
				}
				pos = i + 1
			}
			return 0, 0, false
		}
		for i := pos; i <= limit; i++ {
			b := data[i]
			if b != m.firstLo && b != m.firstHi {
				continue
			}
			matched := true
			for k := 1; k < qLen; k++ {
				if searchLowerASCII(data[i+k]) != m.lowerASCII[k] {
					matched = false
					break
				}
			}
			if matched {
				return i, i + qLen, true
			}
		}
		return 0, 0, false
	}

	// General Unicode case-folded literal search.
	qRunes := m.queryRunes
	if len(qRunes) == 0 {
		return 0, 0, false
	}
	for i := pos; i < len(data); {
		r, sz := utf8.DecodeRune(data[i:])
		if searchFoldEqualRune(r, qRunes[0]) {
			j := i + sz
			matched := true
			for k := 1; k < len(qRunes); k++ {
				if j >= len(data) {
					matched = false
					break
				}
				r2, sz2 := utf8.DecodeRune(data[j:])
				if !searchFoldEqualRune(r2, qRunes[k]) {
					matched = false
					break
				}
				j += sz2
			}
			if matched {
				return i, j, true
			}
		}
		i += sz
	}
	return 0, 0, false
}

// findLastLiteralInSlice finds the last literal match in data with end <= limitEnd.
func (m *searchMatcher) findLastLiteralInSlice(data []byte, limitEnd int, buf *Buffer, baseOff int) (start, end int, ok bool) {
	if limitEnd > len(data) {
		limitEnd = len(data)
	}
	if limitEnd <= 0 {
		return 0, 0, false
	}
	view := data[:limitEnd]

	if !m.opts.CaseFold {
		searchEnd := len(view)
		qLen := len(m.queryBytes)
		for searchEnd >= qLen {
			idx := bytes.LastIndex(view[:searchEnd], m.queryBytes)
			if idx < 0 {
				return 0, 0, false
			}
			if !m.opts.WholeWord || searchCheckWordBoundaries(buf, baseOff+idx, baseOff+idx+qLen) {
				return idx, idx + qLen, true
			}
			searchEnd = idx + qLen - 1
		}
		return 0, 0, false
	}

	if m.asciiFold {
		qLen := len(m.lowerASCII)
		for i := len(view) - qLen; i >= 0; i-- {
			b := view[i]
			if b != m.firstLo && b != m.firstHi {
				continue
			}
			matched := true
			for k := 1; k < qLen; k++ {
				if searchLowerASCII(view[i+k]) != m.lowerASCII[k] {
					matched = false
					break
				}
			}
			if matched {
				if !m.opts.WholeWord || searchCheckWordBoundaries(buf, baseOff+i, baseOff+i+qLen) {
					return i, i + qLen, true
				}
			}
		}
		return 0, 0, false
	}

	// General Unicode case-folded backward search: scan runes forward in view and keep last match.
	bestStart, bestEnd := -1, -1
	pos := 0
	for pos < len(view) {
		s, e, found := m.findNextLiteralInSlice(view, pos)
		if !found {
			break
		}
		if e <= limitEnd && (!m.opts.WholeWord || searchCheckWordBoundaries(buf, baseOff+s, baseOff+e)) {
			bestStart, bestEnd = s, e
		}
		_, sz := utf8.DecodeRune(view[s:])
		if sz <= 0 {
			sz = 1
		}
		pos = s + sz
	}
	if bestStart >= 0 {
		return bestStart, bestEnd, true
	}
	return 0, 0, false
}

func (m *searchMatcher) searchForwardRaw(buf *Buffer, fromOffset, endLimit int) (start, end int, found bool) {
	total := buf.Len()
	if endLimit > total {
		endLimit = total
	}
	if fromOffset < 0 {
		fromOffset = 0
	}
	if fromOffset > endLimit || m.query == "" {
		return 0, 0, false
	}
	if !m.opts.Regexp && fromOffset == endLimit {
		return 0, 0, false
	}

	if m.opts.Regexp {
		return m.searchForwardRegexRaw(buf, fromOffset, endLimit)
	}

	// Windowed literal scan: starts with a small 32KB window for fast local hits,
	// growing up to 256KB for long scans without allocating the full buffer.
	overlap := len(m.query)
	if !m.asciiFold && m.opts.CaseFold {
		// Conservative byte overlap for Unicode case-folded matches.
		overlap = len(m.queryRunes)*utf8.UTFMax + utf8.UTFMax
	}
	winSize := 32 * 1024
	const maxWin = 256 * 1024
	if winSize < overlap*4 {
		winSize = overlap * 4
	}

	var scratch []byte
	cur := searchSnapRuneStart(buf, fromOffset)
	for cur < endLimit {
		winEnd := cur + winSize
		if winEnd > endLimit {
			winEnd = endLimit
		} else {
			winEnd = searchSnapRuneStart(buf, winEnd)
			if winEnd <= cur {
				winEnd = searchNextRuneOffset(buf, cur)
			}
		}

		scratch = buf.ReadBytes(cur, winEnd-cur, scratch[:0])
		pos := 0
		for pos < len(scratch) {
			s, e, ok := m.findNextLiteralInSlice(scratch, pos)
			if !ok {
				break
			}
			absStart := cur + s
			absEnd := cur + e
			if absStart >= fromOffset && absEnd <= endLimit {
				if !m.opts.WholeWord || searchCheckWordBoundaries(buf, absStart, absEnd) {
					return absStart, absEnd, true
				}
			}
			_, sz := utf8.DecodeRune(scratch[s:])
			if sz <= 0 {
				sz = 1
			}
			pos = s + sz
		}

		if winEnd >= endLimit {
			break
		}
		nextCur := winEnd - overlap
		if nextCur <= cur {
			nextCur = cur + 1
		}
		cur = searchSnapRuneStart(buf, nextCur)
		if winSize < maxWin {
			winSize *= 2
			if winSize > maxWin {
				winSize = maxWin
			}
		}
	}
	return 0, 0, false
}

func (m *searchMatcher) searchForwardRegexRaw(buf *Buffer, fromOffset, endLimit int) (start, end int, found bool) {
	total := buf.Len()
	const initWin = 32 * 1024
	const maxWin = 256 * 1024
	const overlapBytes = 4096

	winSize := initWin
	var scratch []byte
	cur := searchSnapRuneStart(buf, fromOffset)

	for {
		// Align chunk end to a line boundary when possible for clean multiline matching.
		winEnd := cur + winSize
		if winEnd >= endLimit {
			winEnd = endLimit
		} else {
			line := buf.OffsetToLine(winEnd)
			_, le := buf.LineBounds(line)
			if le <= endLimit && le-cur <= maxWin*2 {
				winEnd = le
				if winEnd < endLimit {
					// Include trailing '\n' if within endLimit.
					if b, ok := searchByteAt(buf, winEnd); ok && b == '\n' {
						winEnd++
					}
				}
			} else {
				winEnd = searchSnapRuneStart(buf, winEnd)
			}
			if winEnd <= cur {
				winEnd = searchNextRuneOffset(buf, cur)
				if winEnd > endLimit {
					winEnd = endLimit
				}
			}
		}

		scratch = buf.ReadBytes(cur, winEnd-cur, scratch[:0])
		pos := 0
		for pos <= len(scratch) {
			loc := m.re.FindIndex(scratch[pos:])
			if loc == nil {
				break
			}
			relStart := pos + loc[0]
			relEnd := pos + loc[1]
			absStart := cur + relStart
			absEnd := cur + relEnd

			valid := absStart >= fromOffset && absEnd <= endLimit
			if valid && m.opts.WholeWord && !searchCheckWordBoundaries(buf, absStart, absEnd) {
				valid = false
			}
			if valid {
				checkPrev := m.hasStartAnchor && relStart == pos && absStart > 0
				checkNext := m.hasEndAnchor && relEnd == len(scratch) && absEnd < total
				if (checkPrev || checkNext) && !m.verifyRegexBoundaryBuf(buf, absStart, absEnd) {
					valid = false
				}
			}
			if valid {
				return absStart, absEnd, true
			}

			if relStart >= len(scratch) {
				break
			}
			_, sz := utf8.DecodeRune(scratch[relStart:])
			if sz <= 0 {
				sz = 1
			}
			pos = relStart + sz
		}

		if winEnd >= endLimit {
			break
		}
		nextCur := winEnd - overlapBytes
		if nextCur <= cur {
			nextCur = winEnd
		} else {
			// Snap nextCur to a line start if close, otherwise rune start.
			line := buf.OffsetToLine(nextCur)
			ls := buf.LineStartOffset(line)
			if ls > cur && ls < winEnd {
				nextCur = ls
			} else {
				nextCur = searchSnapRuneStart(buf, nextCur)
			}
		}
		if nextCur <= cur {
			nextCur = winEnd
		}
		cur = nextCur
		if winSize < maxWin {
			winSize *= 2
			if winSize > maxWin {
				winSize = maxWin
			}
		}
	}
	return 0, 0, false
}

func (m *searchMatcher) searchBackwardRaw(buf *Buffer, fromOffset int) (start, end int, found bool) {
	total := buf.Len()
	fromOffset = searchClamp(fromOffset, 0, total)
	if m.query == "" || fromOffset == 0 {
		return 0, 0, false
	}

	if m.opts.Regexp {
		return m.searchBackwardRegexRaw(buf, fromOffset)
	}

	overlap := len(m.query)
	if !m.asciiFold && m.opts.CaseFold {
		overlap = len(m.queryRunes)*utf8.UTFMax + utf8.UTFMax
	}
	winSize := 32 * 1024
	const maxWin = 256 * 1024
	if winSize < overlap*4 {
		winSize = overlap * 4
	}

	var scratch []byte
	curEnd := fromOffset
	for curEnd > 0 {
		winStart := curEnd - winSize
		if winStart < 0 {
			winStart = 0
		} else {
			winStart = searchSnapRuneStart(buf, winStart)
		}
		scratch = buf.ReadBytes(winStart, curEnd-winStart, scratch[:0])
		if s, e, ok := m.findLastLiteralInSlice(scratch, len(scratch), buf, winStart); ok {
			return winStart + s, winStart + e, true
		}
		if winStart == 0 {
			break
		}
		nextEnd := winStart + overlap
		if nextEnd >= curEnd {
			nextEnd = curEnd - 1
		}
		curEnd = searchSnapRuneStart(buf, nextEnd)
		if curEnd <= 0 {
			break
		}
		if winSize < maxWin {
			winSize *= 2
			if winSize > maxWin {
				winSize = maxWin
			}
		}
	}
	return 0, 0, false
}

func (m *searchMatcher) searchBackwardRegexRaw(buf *Buffer, fromOffset int) (start, end int, found bool) {
	total := buf.Len()
	const initWin = 32 * 1024
	const maxWin = 256 * 1024
	const overlapBytes = 4096

	winSize := initWin
	var scratch []byte
	curEnd := fromOffset

	for curEnd > 0 {
		winStart := curEnd - winSize
		if winStart <= 0 {
			winStart = 0
		} else {
			line := buf.OffsetToLine(winStart)
			ls := buf.LineStartOffset(line)
			if curEnd-ls <= maxWin*2 {
				winStart = ls
			} else {
				winStart = searchSnapRuneStart(buf, winStart)
			}
		}

		scratch = buf.ReadBytes(winStart, curEnd-winStart, scratch[:0])
		bestStart, bestEnd := -1, -1
		pos := 0
		for pos <= len(scratch) {
			loc := m.re.FindIndex(scratch[pos:])
			if loc == nil {
				break
			}
			relStart := pos + loc[0]
			relEnd := pos + loc[1]
			absStart := winStart + relStart
			absEnd := winStart + relEnd

			// Backward search requires match to end at or before fromOffset and start before fromOffset.
			valid := absEnd <= fromOffset && absStart < fromOffset
			if valid && m.opts.WholeWord && !searchCheckWordBoundaries(buf, absStart, absEnd) {
				valid = false
			}
			if valid {
				checkPrev := m.hasStartAnchor && relStart == pos && absStart > 0
				checkNext := m.hasEndAnchor && relEnd == len(scratch) && absEnd < total
				if (checkPrev || checkNext) && !m.verifyRegexBoundaryBuf(buf, absStart, absEnd) {
					valid = false
				}
			}
			if valid {
				bestStart, bestEnd = absStart, absEnd
			}

			if relEnd > relStart {
				// Step by 1 rune from relStart so we never miss a later overlapping
				// match closer to curEnd (e.g. "aa" in "aaa" backward).
				_, sz := utf8.DecodeRune(scratch[relStart:])
				if sz <= 0 {
					sz = 1
				}
				pos = relStart + sz
			} else {
				if relStart >= len(scratch) {
					break
				}
				_, sz := utf8.DecodeRune(scratch[relStart:])
				if sz <= 0 {
					sz = 1
				}
				pos = relStart + sz
			}
		}

		if bestStart >= 0 {
			return bestStart, bestEnd, true
		}
		if winStart == 0 {
			break
		}
		nextEnd := winStart + overlapBytes
		if nextEnd >= curEnd {
			nextEnd = winStart
		} else {
			nextEnd = searchSnapRuneStart(buf, nextEnd)
		}
		curEnd = nextEnd
		if winSize < maxWin {
			winSize *= 2
			if winSize > maxWin {
				winSize = maxWin
			}
		}
	}
	return 0, 0, false
}

func makeSearchMatch(buf *Buffer, start, end int) SearchMatch {
	line, col := buf.OffsetToLineCol(start)
	return SearchMatch{
		Start: start,
		End:   end,
		Line:  line,
		Col:   col,
	}
}

// SearchForward searches buf forward from byte offset fromOffset for query.
func SearchForward(buf *Buffer, query string, fromOffset int, opts SearchOptions) (SearchMatch, bool, error) {
	m, err := compileSearchMatcher(query, opts)
	if err != nil {
		return SearchMatch{}, false, err
	}
	if buf == nil || query == "" {
		return SearchMatch{}, false, nil
	}
	fromOffset = searchClamp(fromOffset, 0, buf.Len())
	s, e, ok := m.searchForwardRaw(buf, fromOffset, buf.Len())
	if !ok {
		return SearchMatch{}, false, nil
	}
	return makeSearchMatch(buf, s, e), true, nil
}

// SearchForwardWrap searches buf forward from fromOffset and wraps to offset 0
// if no match is found before EOF. The third return value reports whether the
// search wrapped around.
func SearchForwardWrap(buf *Buffer, query string, fromOffset int, opts SearchOptions) (SearchMatch, bool, bool, error) {
	m, err := compileSearchMatcher(query, opts)
	if err != nil {
		return SearchMatch{}, false, false, err
	}
	if buf == nil || query == "" {
		return SearchMatch{}, false, false, nil
	}
	fromOffset = searchClamp(fromOffset, 0, buf.Len())
	if s, e, ok := m.searchForwardRaw(buf, fromOffset, buf.Len()); ok {
		return makeSearchMatch(buf, s, e), true, false, nil
	}
	if fromOffset > 0 {
		if s, e, ok := m.searchForwardRaw(buf, 0, buf.Len()); ok {
			return makeSearchMatch(buf, s, e), true, true, nil
		}
	}
	return SearchMatch{}, false, false, nil
}

// SearchBackward searches buf backward for the last match ending at or before fromOffset.
func SearchBackward(buf *Buffer, query string, fromOffset int, opts SearchOptions) (SearchMatch, bool, error) {
	m, err := compileSearchMatcher(query, opts)
	if err != nil {
		return SearchMatch{}, false, err
	}
	if buf == nil || query == "" {
		return SearchMatch{}, false, nil
	}
	fromOffset = searchClamp(fromOffset, 0, buf.Len())
	s, e, ok := m.searchBackwardRaw(buf, fromOffset)
	if !ok {
		return SearchMatch{}, false, nil
	}
	return makeSearchMatch(buf, s, e), true, nil
}

// SearchBackwardWrap searches buf backward from fromOffset and wraps to EOF
// if no match is found before BOF. The third return value reports whether the
// search wrapped around.
func SearchBackwardWrap(buf *Buffer, query string, fromOffset int, opts SearchOptions) (SearchMatch, bool, bool, error) {
	m, err := compileSearchMatcher(query, opts)
	if err != nil {
		return SearchMatch{}, false, false, err
	}
	if buf == nil || query == "" {
		return SearchMatch{}, false, false, nil
	}
	total := buf.Len()
	fromOffset = searchClamp(fromOffset, 0, total)
	if s, e, ok := m.searchBackwardRaw(buf, fromOffset); ok {
		return makeSearchMatch(buf, s, e), true, false, nil
	}
	if fromOffset < total {
		if s, e, ok := m.searchBackwardRaw(buf, total); ok {
			return makeSearchMatch(buf, s, e), true, true, nil
		}
	}
	return SearchMatch{}, false, false, nil
}

// FindMatchesInLines finds all non-overlapping matches in the half-open line
// range [startLine, endLine). Only the bytes of that line range are read from
// buf, making viewport highlighting and Flash labeling O(viewport size) even on
// multi-megabyte buffers.
func FindMatchesInLines(buf *Buffer, query string, startLine, endLine int, opts SearchOptions) ([]SearchMatch, error) {
	m, err := compileSearchMatcher(query, opts)
	if err != nil {
		return nil, err
	}
	if buf == nil || query == "" {
		return nil, nil
	}
	totalLines := buf.LineCount()
	if startLine < 0 {
		startLine = 0
	}
	if endLine > totalLines {
		endLine = totalLines
	}
	if startLine >= endLine {
		return nil, nil
	}

	rangeStart := buf.LineStartOffset(startLine)
	var rangeEnd int
	if endLine >= totalLines {
		rangeEnd = buf.Len()
	} else {
		rangeEnd = buf.LineStartOffset(endLine) - 1
	}
	if rangeEnd < rangeStart {
		rangeEnd = rangeStart
	}

	data := buf.ReadBytes(rangeStart, rangeEnd-rangeStart, nil)
	total := buf.Len()

	var prevOutside, nextOutside rune
	var hasPrev, hasNext bool
	if rangeStart > 0 {
		r, sz := searchPrevRune(buf, rangeStart)
		if sz > 0 {
			prevOutside, hasPrev = r, true
		}
	}
	if rangeEnd < total {
		r, sz := searchRuneAt(buf, rangeEnd)
		if sz > 0 {
			nextOutside, hasNext = r, true
		}
	}

	var matches []SearchMatch
	curLine := startLine
	curPos := 0
	curCol := 0

	advanceLineCol := func(target int) (int, int) {
		for curPos < target {
			if data[curPos] == '\n' {
				curLine++
				curCol = 0
				curPos++
				continue
			}
			if data[curPos] < utf8.RuneSelf {
				curCol++
				curPos++
				continue
			}
			_, sz := utf8.DecodeRune(data[curPos:])
			if sz <= 0 {
				sz = 1
			}
			curCol++
			curPos += sz
		}
		return curLine, curCol
	}

	pos := 0
	for pos <= len(data) {
		var relStart, relEnd int
		var ok bool
		if m.opts.Regexp {
			loc := m.re.FindIndex(data[pos:])
			if loc != nil {
				relStart = pos + loc[0]
				relEnd = pos + loc[1]
				ok = true
			}
		} else {
			if pos >= len(data) {
				break
			}
			relStart, relEnd, ok = m.findNextLiteralInSlice(data, pos)
		}
		if !ok {
			break
		}

		absStart := rangeStart + relStart
		absEnd := rangeStart + relEnd
		valid := true
		if m.opts.WholeWord && !searchCheckWordBoundariesSlice(data, relStart, relEnd, prevOutside, hasPrev, nextOutside, hasNext) {
			valid = false
		}
		if valid && m.opts.Regexp {
			checkPrev := m.hasStartAnchor && relStart == pos && absStart > 0
			checkNext := m.hasEndAnchor && relEnd == len(data) && absEnd < total
			if (checkPrev || checkNext) && !m.verifyRegexBoundaryBuf(buf, absStart, absEnd) {
				valid = false
			}
		}

		if valid {
			ln, col := advanceLineCol(relStart)
			matches = append(matches, SearchMatch{
				Start: absStart,
				End:   absEnd,
				Line:  ln,
				Col:   col,
			})
			if relEnd > relStart {
				pos = relEnd
				continue
			}
		}

		if relStart >= len(data) {
			break
		}
		_, sz := utf8.DecodeRune(data[relStart:])
		if sz <= 0 {
			sz = 1
		}
		pos = relStart + sz
	}

	return matches, nil
}

// CountMatches returns the total number of non-overlapping matches in buf.
func CountMatches(buf *Buffer, query string, opts SearchOptions) (int, error) {
	m, err := compileSearchMatcher(query, opts)
	if err != nil {
		return 0, err
	}
	if buf == nil || query == "" {
		return 0, nil
	}
	total := buf.Len()
	count := 0
	pos := 0
	for pos <= total {
		s, e, ok := m.searchForwardRaw(buf, pos, total)
		if !ok {
			break
		}
		count++
		if e > s {
			pos = e
		} else {
			if s >= total {
				break
			}
			pos = searchNextRuneOffset(buf, s)
		}
	}
	return count, nil
}

// findMatchesInSingleLine finds all non-overlapping matches inside a single line
// slice (without trailing '\n'). Because lines are bounded by BOF/EOF or '\n',
// word boundaries and ^/$ are exact on the line slice.
func (m *searchMatcher) findMatchesInSingleLine(lineBytes []byte, lineIdx, lineStartOff int) []SearchMatch {
	var matches []SearchMatch
	curPos := 0
	curCol := 0
	advanceCol := func(target int) int {
		for curPos < target {
			if lineBytes[curPos] < utf8.RuneSelf {
				curCol++
				curPos++
				continue
			}
			_, sz := utf8.DecodeRune(lineBytes[curPos:])
			if sz <= 0 {
				sz = 1
			}
			curCol++
			curPos += sz
		}
		return curCol
	}

	pos := 0
	for pos <= len(lineBytes) {
		var relStart, relEnd int
		var ok bool
		if m.opts.Regexp {
			loc := m.re.FindIndex(lineBytes[pos:])
			if loc != nil {
				relStart = pos + loc[0]
				relEnd = pos + loc[1]
				ok = true
			}
		} else {
			if pos >= len(lineBytes) {
				break
			}
			relStart, relEnd, ok = m.findNextLiteralInSlice(lineBytes, pos)
		}
		if !ok {
			break
		}

		valid := true
		if m.opts.WholeWord && !searchCheckWordBoundariesSlice(lineBytes, relStart, relEnd, 0, false, 0, false) {
			valid = false
		}
		if valid && m.opts.Regexp && m.hasStartAnchor && relStart == pos && pos > 0 {
			prevR, prevSz := utf8.DecodeLastRune(lineBytes[:relStart])
			var nextR rune
			hasNext := false
			if relEnd < len(lineBytes) {
				r, sz := utf8.DecodeRune(lineBytes[relEnd:])
				if sz > 0 {
					nextR, hasNext = r, true
				}
			}
			if !m.verifyRegexMatchInContext(lineBytes[relStart:relEnd], prevR, prevSz > 0, nextR, hasNext) {
				valid = false
			}
		}

		if valid {
			col := advanceCol(relStart)
			matches = append(matches, SearchMatch{
				Start: lineStartOff + relStart,
				End:   lineStartOff + relEnd,
				Line:  lineIdx,
				Col:   col,
			})
			if relEnd > relStart {
				pos = relEnd
				continue
			}
		}

		if relStart >= len(lineBytes) {
			break
		}
		_, sz := utf8.DecodeRune(lineBytes[relStart:])
		if sz <= 0 {
			sz = 1
		}
		pos = relStart + sz
	}
	return matches
}

// OccurLines scans buf line by line and returns an OccurEntry for every line
// containing at least one match of query.
func OccurLines(buf *Buffer, query string, opts SearchOptions) ([]OccurEntry, error) {
	m, err := compileSearchMatcher(query, opts)
	if err != nil {
		return nil, err
	}
	if buf == nil || query == "" {
		return nil, nil
	}

	var entries []OccurEntry
	var lineBuf []byte
	lineIdx := 0
	lineStart := 0
	hasTrailingLF := false

	processLine := func(lb []byte, idx, startOff int) {
		matches := m.findMatchesInSingleLine(lb, idx, startOff)
		if len(matches) > 0 {
			entries = append(entries, OccurEntry{
				Line:    idx,
				Text:    string(lb),
				Matches: matches,
			})
		}
	}

	buf.ForEachChunk(0, buf.Len(), func(chunk []byte) bool {
		for len(chunk) > 0 {
			nl := bytes.IndexByte(chunk, '\n')
			if nl < 0 {
				lineBuf = append(lineBuf, chunk...)
				hasTrailingLF = false
				break
			}
			lineBuf = append(lineBuf, chunk[:nl]...)
			processLine(lineBuf, lineIdx, lineStart)
			lineStart += len(lineBuf) + 1
			lineIdx++
			lineBuf = lineBuf[:0]
			hasTrailingLF = true
			chunk = chunk[nl+1:]
		}
		return true
	})

	if len(lineBuf) > 0 || (!hasTrailingLF && buf.Len() == 0) {
		processLine(lineBuf, lineIdx, lineStart)
	}
	return entries, nil
}

func (m *searchMatcher) expandRegexReplacement(buf *Buffer, absStart, absEnd int, replacement string) string {
	matchBytes := buf.ReadBytes(absStart, absEnd-absStart, nil)
	total := buf.Len()

	var prevR, nextR rune
	var hasPrev, hasNext bool
	if m.hasStartAnchor && absStart > 0 {
		if r, sz := searchPrevRune(buf, absStart); sz > 0 {
			prevR, hasPrev = r, true
		}
	}
	if m.hasEndAnchor && absEnd < total {
		if r, sz := searchRuneAt(buf, absEnd); sz > 0 {
			nextR, hasNext = r, true
		}
	}

	if !hasPrev && !hasNext {
		if sub := m.re.FindSubmatchIndex(matchBytes); sub != nil {
			return string(m.re.Expand(nil, []byte(replacement), matchBytes, sub))
		}
		return replacement
	}

	var prevBytes, nextBytes [utf8.UTFMax]byte
	var probe []byte
	var probeRe *regexp.Regexp
	prefixLen := 0

	switch {
	case hasPrev && hasNext:
		pn := utf8.EncodeRune(prevBytes[:], prevR)
		nn := utf8.EncodeRune(nextBytes[:], nextR)
		probe = make([]byte, 0, 1+pn+len(matchBytes)+nn+1)
		probe = append(probe, 0)
		probe = append(probe, prevBytes[:pn]...)
		prefixLen = 1 + pn
		probe = append(probe, matchBytes...)
		probe = append(probe, nextBytes[:nn]...)
		probe = append(probe, 0)
		probeRe = m.reProbeBoth
	case hasPrev:
		pn := utf8.EncodeRune(prevBytes[:], prevR)
		probe = make([]byte, 0, 1+pn+len(matchBytes))
		probe = append(probe, 0)
		probe = append(probe, prevBytes[:pn]...)
		prefixLen = 1 + pn
		probe = append(probe, matchBytes...)
		probeRe = m.reProbePrev
	default:
		nn := utf8.EncodeRune(nextBytes[:], nextR)
		probe = make([]byte, 0, len(matchBytes)+nn+1)
		probe = append(probe, matchBytes...)
		probe = append(probe, nextBytes[:nn]...)
		probe = append(probe, 0)
		probeRe = m.reProbeNext
	}

	endInProbe := prefixLen + len(matchBytes)
	if sub := probeRe.FindSubmatchIndex(probe); sub != nil {
		// Narrow group 0 to the actual match bytes so $0 expands to the match only
		// while capture groups $1.. and ${name} remain intact.
		sub[0] = prefixLen
		sub[1] = endInProbe
		return string(m.re.Expand(nil, []byte(replacement), probe, sub))
	}
	if sub := m.re.FindSubmatchIndex(matchBytes); sub != nil {
		return string(m.re.Expand(nil, []byte(replacement), matchBytes, sub))
	}
	return replacement
}

type replaceOp struct {
	start int
	end   int
	repl  string
}

// ReplaceAll replaces every non-overlapping match of query at or after fromOffset
// with replacement in a single undo group. When opts.Regexp is true, standard Go
// regexp template expansion ($0, $1, ${name}, $$) is applied to replacement.
// Returns the number of replacements performed.
func ReplaceAll(buf *Buffer, query, replacement string, fromOffset int, opts SearchOptions) (int, error) {
	m, err := compileSearchMatcher(query, opts)
	if err != nil {
		return 0, err
	}
	if buf == nil || query == "" {
		return 0, nil
	}
	total := buf.Len()
	fromOffset = searchClamp(fromOffset, 0, total)

	var ops []replaceOp
	pos := fromOffset
	for pos <= total {
		s, e, ok := m.searchForwardRaw(buf, pos, total)
		if !ok {
			break
		}
		repl := replacement
		if opts.Regexp {
			repl = m.expandRegexReplacement(buf, s, e, replacement)
		}
		ops = append(ops, replaceOp{start: s, end: e, repl: repl})
		if e > s {
			pos = e
		} else {
			if s >= total {
				break
			}
			pos = searchNextRuneOffset(buf, s)
		}
	}

	if len(ops) == 0 {
		return 0, nil
	}

	buf.BeginUndoGroup()
	defer buf.EndUndoGroup()
	for i := len(ops) - 1; i >= 0; i-- {
		op := ops[i]
		if op.end > op.start {
			buf.Delete(op.start, op.end-op.start)
		}
		if len(op.repl) > 0 {
			buf.Insert(op.start, op.repl)
		}
	}
	return len(ops), nil
}

type byteRange struct {
	start int
	end   int
}

// DeleteLinesMatching deletes lines matching query (when keepMatching is false,
// like Emacs flush-lines / delete-matching-lines) or deletes lines NOT matching
// query (when keepMatching is true, like Emacs keep-lines / delete-non-matching-lines).
// All deletions are wrapped in a single undo group. Returns the number of deleted lines.
func DeleteLinesMatching(buf *Buffer, query string, keepMatching bool, opts SearchOptions) (int, error) {
	m, err := compileSearchMatcher(query, opts)
	if err != nil {
		return 0, err
	}
	if buf == nil || query == "" || buf.Len() == 0 {
		return 0, nil
	}

	var toDelete []byteRange
	var lineBuf []byte
	lineIdx := 0
	lineStart := 0
	hasTrailingLF := false

	checkLine := func(lb []byte, idx, startOff, endOff int) {
		matched := len(m.findMatchesInSingleLine(lb, idx, startOff)) > 0
		shouldDelete := (!keepMatching && matched) || (keepMatching && !matched)
		if shouldDelete && endOff > startOff {
			toDelete = append(toDelete, byteRange{start: startOff, end: endOff})
		}
	}

	buf.ForEachChunk(0, buf.Len(), func(chunk []byte) bool {
		for len(chunk) > 0 {
			nl := bytes.IndexByte(chunk, '\n')
			if nl < 0 {
				lineBuf = append(lineBuf, chunk...)
				hasTrailingLF = false
				break
			}
			lineBuf = append(lineBuf, chunk[:nl]...)
			endOff := lineStart + len(lineBuf) + 1 // include '\n'
			checkLine(lineBuf, lineIdx, lineStart, endOff)
			lineStart = endOff
			lineIdx++
			lineBuf = lineBuf[:0]
			hasTrailingLF = true
			chunk = chunk[nl+1:]
		}
		return true
	})

	// Process final line without trailing '\n' (skip empty sentinel after final '\n').
	if !hasTrailingLF && len(lineBuf) > 0 {
		checkLine(lineBuf, lineIdx, lineStart, lineStart+len(lineBuf))
	}

	if len(toDelete) == 0 {
		return 0, nil
	}

	buf.BeginUndoGroup()
	defer buf.EndUndoGroup()
	for i := len(toDelete) - 1; i >= 0; i-- {
		r := toDelete[i]
		buf.Delete(r.start, r.end-r.start)
	}
	return len(toDelete), nil
}

func searchVisualColAt(buf *Buffer, lineStart, targetOffset int) int {
	if targetOffset <= lineStart {
		return 0
	}
	const tabWidth = 4
	visCol := 0
	var tail [utf8.UTFMax]byte
	tailLen := 0

	advanceRune := func(r rune) {
		if r == '\t' {
			visCol += tabWidth - (visCol % tabWidth)
			return
		}
		if r < 0x20 || r == 0x7f {
			visCol += 2
			return
		}
		visCol += RuneWidth(r)
	}

	buf.ForEachChunk(lineStart, targetOffset, func(chunk []byte) bool {
		if tailLen > 0 {
			for len(chunk) > 0 && tailLen < utf8.UTFMax {
				tail[tailLen] = chunk[0]
				tailLen++
				chunk = chunk[1:]
				if utf8.FullRune(tail[:tailLen]) {
					r, sz := utf8.DecodeRune(tail[:tailLen])
					advanceRune(r)
					rem := tailLen - sz
					if rem > 0 {
						copy(tail[:], tail[sz:tailLen])
					}
					tailLen = rem
					if tailLen == 0 {
						break
					}
				}
			}
		}
		for len(chunk) > 0 {
			if chunk[0] < utf8.RuneSelf {
				advanceRune(rune(chunk[0]))
				chunk = chunk[1:]
				continue
			}
			if !utf8.FullRune(chunk) {
				tailLen = copy(tail[:], chunk)
				break
			}
			r, sz := utf8.DecodeRune(chunk)
			advanceRune(r)
			chunk = chunk[sz:]
		}
		return true
	})
	return visCol
}

// ComputeFlashLabels allocates single-key Flash jump labels for visible matches
// relative to buf.Point() using ComputeFlashLabelsFrom.
func ComputeFlashLabels(buf *Buffer, matches []SearchMatch) []FlashLabel {
	if buf == nil {
		return nil
	}
	return ComputeFlashLabelsFrom(buf, matches, buf.Point())
}

// ComputeFlashLabelsFrom allocates single-key Flash jump labels for visible matches
// using the kitty-qemacs successor-character collision-avoidance algorithm,
// prioritizing matches farther from cursorOffset first so distant targets receive
// the primary jump keys and the 26-label budget.
//
// Pass A collects the lowercased rune immediately following each visible match
// (at match.End) into a collision set so typing a valid continuation of the
// search query never accidentally triggers a Flash jump.
//
// Pass B sorts matches by descending distance from cursorOffset and assigns each
// match the next unused rune from FlashAlphabet not in the collision set, placing
// the label on the first rune of the match (match.Start).
func ComputeFlashLabelsFrom(buf *Buffer, matches []SearchMatch, cursorOffset int) []FlashLabel {
	if buf == nil || len(matches) == 0 {
		return nil
	}
	total := buf.Len()
	if cursorOffset < 0 {
		cursorOffset = 0
	}
	if cursorOffset > total {
		cursorOffset = total
	}
	cursorLine := buf.OffsetToLine(cursorOffset)

	// Pass A: gather lowercased successor runes immediately following visible matches,
	// and collect valid matches to prioritize farthest-first from cursorOffset.
	var succSet [256]bool
	ordered := make([]SearchMatch, 0, len(matches))
	for _, m := range matches {
		if m.Start < 0 || m.End <= m.Start || m.End > total {
			continue
		}
		ordered = append(ordered, m)
		if m.End < total {
			r, sz := searchRuneAt(buf, m.End)
			if sz > 0 {
				lr := unicode.ToLower(r)
				if lr >= 0 && lr < 256 {
					succSet[lr] = true
				}
			}
		}
	}
	if len(ordered) == 0 {
		return nil
	}

	absInt := func(x int) int {
		if x < 0 {
			return -x
		}
		return x
	}
	sort.SliceStable(ordered, func(i, j int) bool {
		di := absInt(ordered[i].Start - cursorOffset)
		dj := absInt(ordered[j].Start - cursorOffset)
		if di != dj {
			return di > dj
		}
		li := absInt(ordered[i].Line - cursorLine)
		lj := absInt(ordered[j].Line - cursorLine)
		if li != lj {
			return li > lj
		}
		return ordered[i].Start < ordered[j].Start
	})

	// Pass B: assign next non-colliding FlashAlphabet rune and compute label position.
	labels := make([]FlashLabel, 0, len(ordered))
	alphaIdx := 0
	for _, m := range ordered {
		for alphaIdx < len(FlashAlphabet) && succSet[FlashAlphabet[alphaIdx]] {
			alphaIdx++
		}
		if alphaIdx >= len(FlashAlphabet) {
			break
		}
		lbl := rune(FlashAlphabet[alphaIdx])
		alphaIdx++

		labelOff := m.Start

		line := buf.OffsetToLine(labelOff)
		lineStart, _ := buf.LineBounds(line)
		replaceByteCol := labelOff - lineStart
		visCol := searchVisualColAt(buf, lineStart, labelOff)

		labels = append(labels, FlashLabel{
			Label:          lbl,
			Match:          m,
			Line:           line,
			VisualCol:      visCol,
			ReplaceByteCol: replaceByteCol,
		})
	}
	return labels
}

// LookupFlashLabel finds the FlashLabel assigned to r.
func LookupFlashLabel(labels []FlashLabel, r rune) (FlashLabel, bool) {
	for _, fl := range labels {
		if fl.Label == r {
			return fl, true
		}
	}
	return FlashLabel{}, false
}
