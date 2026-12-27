package editor

import (
	"bytes"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

type pieceSource uint8

const (
	sourceOrig pieceSource = iota
	sourceAdd
)

type pieceNode struct {
	source       pieceSource
	offset       int // byte start in backing buffer
	length       int // byte length (> 0)
	lfIndex      int // start index in backing buffer's LF offset slice
	lfCount      int // number of '\n' bytes in [offset, offset+length)
	subtreeBytes int
	subtreeLFs   int
	height       int
	left, right  *pieceNode
}

func nodeHeight(n *pieceNode) int {
	if n == nil {
		return 0
	}
	return n.height
}

func nodeBytes(n *pieceNode) int {
	if n == nil {
		return 0
	}
	return n.subtreeBytes
}

func nodeLFs(n *pieceNode) int {
	if n == nil {
		return 0
	}
	return n.subtreeLFs
}

func (n *pieceNode) recompute() {
	lh, rh := nodeHeight(n.left), nodeHeight(n.right)
	if lh > rh {
		n.height = lh + 1
	} else {
		n.height = rh + 1
	}
	n.subtreeBytes = nodeBytes(n.left) + n.length + nodeBytes(n.right)
	n.subtreeLFs = nodeLFs(n.left) + n.lfCount + nodeLFs(n.right)
}

func rotateRight(y *pieceNode) *pieceNode {
	x := y.left
	t2 := x.right
	x.right = y
	y.left = t2
	y.recompute()
	x.recompute()
	return x
}

func rotateLeft(x *pieceNode) *pieceNode {
	y := x.right
	t2 := y.left
	y.left = x
	x.right = t2
	x.recompute()
	y.recompute()
	return y
}

func balance(n *pieceNode) *pieceNode {
	bf := nodeHeight(n.left) - nodeHeight(n.right)
	if bf > 1 {
		if nodeHeight(n.left.left) < nodeHeight(n.left.right) {
			n.left = rotateLeft(n.left)
		}
		return rotateRight(n)
	}
	if bf < -1 {
		if nodeHeight(n.right.right) < nodeHeight(n.right.left) {
			n.right = rotateRight(n.right)
		}
		return rotateLeft(n)
	}
	return n
}

func joinRightAVL(tl, k, tr *pieceNode) *pieceNode {
	if nodeHeight(tl.right) <= nodeHeight(tr)+1 {
		k.left = tl.right
		k.right = tr
		k.recompute()
		tl.right = k
		tl.recompute()
		return balance(tl)
	}
	tl.right = joinRightAVL(tl.right, k, tr)
	tl.recompute()
	return balance(tl)
}

func joinLeftAVL(tl, k, tr *pieceNode) *pieceNode {
	if nodeHeight(tr.left) <= nodeHeight(tl)+1 {
		k.left = tl
		k.right = tr.left
		k.recompute()
		tr.left = k
		tr.recompute()
		return balance(tr)
	}
	tr.left = joinLeftAVL(tl, k, tr.left)
	tr.recompute()
	return balance(tr)
}

func joinWithNode(tl, k, tr *pieceNode) *pieceNode {
	if nodeHeight(tl) > nodeHeight(tr)+1 {
		return joinRightAVL(tl, k, tr)
	}
	if nodeHeight(tr) > nodeHeight(tl)+1 {
		return joinLeftAVL(tl, k, tr)
	}
	k.left = tl
	k.right = tr
	k.recompute()
	return k
}

func popMax(n *pieceNode) (*pieceNode, *pieceNode) {
	if n.right == nil {
		left := n.left
		n.left = nil
		n.right = nil
		n.recompute()
		return left, n
	}
	newRight, maxNode := popMax(n.right)
	n.right = newRight
	n.recompute()
	return balance(n), maxNode
}

func joinTrees(tl, tr *pieceNode) *pieceNode {
	if tl == nil {
		return tr
	}
	if tr == nil {
		return tl
	}
	rest, maxNode := popMax(tl)
	return joinWithNode(rest, maxNode, tr)
}

type editKind uint8

const (
	editInsert editKind = iota
	editDelete
)

type editOp struct {
	kind             editKind
	offset           int
	text             string
	pointBefore      int
	pointAfter       int
	markBefore       int
	markActiveBefore bool
	markAfter        int
	markActiveAfter  bool
}

type undoGroup struct {
	ops            []editOp
	revisionBefore uint64
	revisionAfter  uint64
	coalesceable   bool
}

// Buffer is a Piece Table text buffer backed by an immutable original byte slice,
// an append-only add byte slice, and an AVL piece tree with O(log N) line/offset indexing.
type Buffer struct {
	name       string
	path       string
	defaultDir string
	modeName   string

	orig    []byte
	origLFs []int
	add     []byte
	addLFs  []int

	root *pieceNode

	point      int
	mark       int
	markActive bool
	goalCol    int // sticky rune column for consecutive MoveLine calls (-1 when unset)

	revision      uint64
	nextRevision  uint64
	savedRevision uint64

	undoStack     []undoGroup
	redoStack     []undoGroup
	groupDepth    int
	activeGroup   *undoGroup
	coalesceBreak bool

	readOnly      bool
	overwriteMode bool
	ansiStyles    [][]Span

	ImageView           *ImageViewState
	VideoView           *VideoViewState
	InlineImages        map[int]InlineImage
	InlineImagesEnabled bool
	mathOverlays        []MathOverlay
}

func indexNewlines(data []byte) []int {
	count := bytes.Count(data, []byte{'\n'})
	if count == 0 {
		return nil
	}
	lfs := make([]int, 0, count)
	return appendLineStarts(lfs, data, 0)
}

func appendLineStarts(dst []int, data []byte, baseOffset int) []int {
	i := 0
	for i < len(data) {
		idx := bytes.IndexByte(data[i:], '\n')
		if idx < 0 {
			break
		}
		dst = append(dst, baseOffset+i+idx)
		i += idx + 1
	}
	return dst
}

func newBufferFromBytes(name, path string, data []byte) *Buffer {
	b := &Buffer{
		name:          name,
		path:          path,
		orig:          data,
		origLFs:       indexNewlines(data),
		goalCol:       -1,
		coalesceBreak: true,
	}
	if len(data) > 0 {
		b.root = &pieceNode{
			source:       sourceOrig,
			offset:       0,
			length:       len(data),
			lfIndex:      0,
			lfCount:      len(b.origLFs),
			subtreeBytes: len(data),
			subtreeLFs:   len(b.origLFs),
			height:       1,
		}
	}
	return b
}

// NewBuffer creates a new Buffer with the given name and initial UTF-8 content.
func NewBuffer(name, content string) *Buffer {
	var data []byte
	if len(content) > 0 {
		data = []byte(content)
	}
	return newBufferFromBytes(name, "", data)
}

// LoadFile reads a file from disk into a new Piece Table Buffer without extra copying.
func LoadFile(path string) (*Buffer, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	name := filepath.Base(path)
	return newBufferFromBytes(name, path, data), nil
}

// NewImageBuffer creates a read-only buffer representing a standalone image view.
func NewImageBuffer(name, path string, imgW, imgH int) *Buffer {
	return &Buffer{
		name:          name,
		path:          path,
		modeName:      "Image",
		goalCol:       -1,
		coalesceBreak: true,
		readOnly:      true,
		ImageView: &ImageViewState{
			Path:      path,
			Zoom:      1.0,
			ImgWidth:  imgW,
			ImgHeight: imgH,
		},
	}
}

// NewVideoBuffer creates a read-only buffer representing a standalone video view.
func NewVideoBuffer(name, path string) *Buffer {
	return &Buffer{
		name:          name,
		path:          path,
		modeName:      "Video",
		goalCol:       -1,
		coalesceBreak: true,
		readOnly:      true,
		VideoView: &VideoViewState{
			Path: path,
		},
	}
}

// SetInlineImage attaches an inline image below 0-based line (rows <= 0 defaults to 8).
func (b *Buffer) SetInlineImage(line int, path string, rows int) {
	if b == nil || line < 0 || path == "" {
		return
	}
	if rows <= 0 {
		rows = 8
	}
	if b.InlineImages == nil {
		b.InlineImages = make(map[int]InlineImage)
	}
	b.InlineImages[line] = InlineImage{
		Line: line,
		Path: path,
		Rows: rows,
	}
}

// RemoveInlineImage removes any inline image attached to 0-based line.
func (b *Buffer) RemoveInlineImage(line int) {
	if b == nil || b.InlineImages == nil {
		return
	}
	delete(b.InlineImages, line)
}

// ClearInlineImages removes all inline images from the buffer.
func (b *Buffer) ClearInlineImages() {
	if b == nil {
		return
	}
	b.InlineImages = nil
}

// InlineImageAt returns the inline image attached to 0-based line, if any.
func (b *Buffer) InlineImageAt(line int) (InlineImage, bool) {
	if b == nil || b.InlineImages == nil {
		return InlineImage{}, false
	}
	img, ok := b.InlineImages[line]
	if !ok {
		return InlineImage{}, false
	}
	if img.Rows <= 0 {
		img.Rows = 8
	}
	return img, true
}

// ScanInlineImages scans buffer lines for Org and Markdown image links,
// resolves relative paths against filepath.Dir(b.Path) when b.Path is non-empty,
// populates b.InlineImages (default Rows: 8), and returns the number of matches.
func (b *Buffer) ScanInlineImages() int {
	if b == nil {
		return 0
	}
	b.InlineImages = make(map[int]InlineImage)
	total := b.LineCount()
	baseDir := ""
	if b.path != "" {
		baseDir = filepath.Dir(b.path)
	}
	for lineIdx := 0; lineIdx < total; lineIdx++ {
		lineStart, lineEnd := b.LineBounds(lineIdx)
		text := b.ReadAt(lineStart, lineEnd-lineStart)
		target, ok := extractInlineImageLink(text)
		if !ok {
			continue
		}
		if baseDir != "" && !filepath.IsAbs(target) && !strings.Contains(target, "://") {
			target = filepath.Join(baseDir, target)
		}
		b.InlineImages[lineIdx] = InlineImage{
			Line: lineIdx,
			Path: target,
			Rows: 8,
		}
	}
	return len(b.InlineImages)
}

// SaveFile writes the buffer contents to path (or the buffer's existing Path if path is empty).
func (b *Buffer) SaveFile(path string) error {
	target := path
	if target == "" {
		target = b.path
	}
	if target == "" {
		return os.ErrInvalid
	}
	f, err := os.Create(target)
	if err != nil {
		return err
	}
	var writeErr error
	b.ForEachChunk(0, b.Len(), func(chunk []byte) bool {
		if _, err := f.Write(chunk); err != nil {
			writeErr = err
			return false
		}
		return true
	})
	closeErr := f.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	b.path = target
	if b.name == "" {
		b.name = filepath.Base(target)
	}
	b.savedRevision = b.revision
	b.coalesceBreak = true
	return nil
}

// Name returns the buffer name.
func (b *Buffer) Name() string { return b.name }

// SetName updates the buffer name.
func (b *Buffer) SetName(name string) { b.name = name }

// Path returns the associated file path, if any.
func (b *Buffer) Path() string { return b.path }

// SetPath updates the associated file path and its buffer-local default directory.
func (b *Buffer) SetPath(path string) {
	b.path = path
	if path != "" {
		b.defaultDir = filepath.Dir(path)
	}
}

// DefaultDir returns the buffer-local default directory (Emacs default-directory), if set.
func (b *Buffer) DefaultDir() string { return b.defaultDir }

// SetDefaultDir updates the buffer-local default directory.
func (b *Buffer) SetDefaultDir(dir string) { b.defaultDir = dir }

// ModeName returns the buffer's display mode label, if explicitly set.
func (b *Buffer) ModeName() string { return b.modeName }

// SetModeName updates the buffer's display mode label.
func (b *Buffer) SetModeName(name string) { b.modeName = name }

// Dirty reports whether the buffer has unsaved edits.
func (b *Buffer) Dirty() bool { return b.revision != b.savedRevision }

// Revision returns the monotonic edit revision counter for cache invalidation.
func (b *Buffer) Revision() uint64 { return b.revision }

// MarkSaved marks the current buffer revision as clean (saved/reverted).
func (b *Buffer) MarkSaved() {
	b.savedRevision = b.revision
	b.coalesceBreak = true
}

// ReadOnly reports whether the buffer rejects mutating edits.
func (b *Buffer) ReadOnly() bool { return b.readOnly }

// IsReadOnly reports whether the buffer rejects mutating edits.
func (b *Buffer) IsReadOnly() bool { return b.readOnly }

// SetReadOnly toggles read-only mode on the buffer.
func (b *Buffer) SetReadOnly(ro bool) { b.readOnly = ro }

// OverwriteMode reports whether single-rune typing replaces the next rune on the same line.
func (b *Buffer) OverwriteMode() bool { return b.overwriteMode }

// SetOverwriteMode toggles overwrite mode on the buffer.
func (b *Buffer) SetOverwriteMode(ow bool) { b.overwriteMode = ow }

// ANSIStyles returns the per-line ANSI style spans attached to the buffer, if any.
func (b *Buffer) ANSIStyles() [][]Span { return b.ansiStyles }

// SetANSIStyles attaches per-line ANSI style spans to the buffer for automatic rendering.
func (b *Buffer) SetANSIStyles(styles [][]Span) { b.ansiStyles = styles }

// Len returns the total byte length of the buffer.
func (b *Buffer) Len() int { return nodeBytes(b.root) }

// LineCount returns the number of lines in the buffer (always >= 1).
func (b *Buffer) LineCount() int { return nodeLFs(b.root) + 1 }

func (b *Buffer) backing(src pieceSource) []byte {
	if src == sourceOrig {
		return b.orig
	}
	return b.add
}

func (b *Buffer) lineStarts(src pieceSource) []int {
	if src == sourceOrig {
		return b.origLFs
	}
	return b.addLFs
}

func (b *Buffer) splitPieceNode(n *pieceNode, rel int) (*pieceNode, *pieceNode) {
	lfs := b.lineStarts(n.source)
	splitBufPos := n.offset + rel
	leftLFCount := sort.Search(n.lfCount, func(i int) bool {
		return lfs[n.lfIndex+i] >= splitBufPos
	})
	lp := &pieceNode{
		source:       n.source,
		offset:       n.offset,
		length:       rel,
		lfIndex:      n.lfIndex,
		lfCount:      leftLFCount,
		subtreeBytes: rel,
		subtreeLFs:   leftLFCount,
		height:       1,
	}
	rp := &pieceNode{
		source:       n.source,
		offset:       splitBufPos,
		length:       n.length - rel,
		lfIndex:      n.lfIndex + leftLFCount,
		lfCount:      n.lfCount - leftLFCount,
		subtreeBytes: n.length - rel,
		subtreeLFs:   n.lfCount - leftLFCount,
		height:       1,
	}
	return lp, rp
}

func (b *Buffer) splitTree(n *pieceNode, offset int) (*pieceNode, *pieceNode) {
	if n == nil {
		return nil, nil
	}
	if offset <= 0 {
		return nil, n
	}
	if offset >= n.subtreeBytes {
		return n, nil
	}
	leftBytes := nodeBytes(n.left)
	nLeft, nRight := n.left, n.right
	if offset < leftBytes {
		ll, lr := b.splitTree(nLeft, offset)
		n.left, n.right = nil, nil
		return ll, joinWithNode(lr, n, nRight)
	}
	if offset == leftBytes {
		n.left, n.right = nil, nil
		n.recompute()
		return nLeft, joinWithNode(nil, n, nRight)
	}
	if offset < leftBytes+n.length {
		rel := offset - leftBytes
		lp, rp := b.splitPieceNode(n, rel)
		return joinWithNode(nLeft, lp, nil), joinWithNode(nil, rp, nRight)
	}
	if offset == leftBytes+n.length {
		n.left, n.right = nil, nil
		n.recompute()
		return joinWithNode(nLeft, n, nil), nRight
	}
	rl, rr := b.splitTree(nRight, offset-leftBytes-n.length)
	n.left, n.right = nil, nil
	return joinWithNode(nLeft, n, rl), rr
}

func (b *Buffer) insertRaw(offset int, text string) {
	if len(text) == 0 {
		return
	}
	addStart := len(b.add)
	lfStart := len(b.addLFs)
	b.add = append(b.add, text...)
	b.addLFs = appendLineStarts(b.addLFs, b.add[addStart:], addStart)
	lfCount := len(b.addLFs) - lfStart

	left, right := b.splitTree(b.root, offset)
	if left != nil {
		rest, last := popMax(left)
		if last.source == sourceAdd && last.offset+last.length == addStart {
			// Extend the contiguous add piece in place to avoid node churn when typing.
			last.length += len(text)
			last.lfCount += lfCount
			last.recompute()
			b.root = joinWithNode(rest, last, right)
			return
		}
		left = joinWithNode(rest, last, nil)
	}
	mid := &pieceNode{
		source:       sourceAdd,
		offset:       addStart,
		length:       len(text),
		lfIndex:      lfStart,
		lfCount:      lfCount,
		subtreeBytes: len(text),
		subtreeLFs:   lfCount,
		height:       1,
	}
	b.root = joinWithNode(left, mid, right)
}

func (b *Buffer) deleteRaw(offset, length int) {
	if length <= 0 || b.root == nil {
		return
	}
	left, rest := b.splitTree(b.root, offset)
	_, right := b.splitTree(rest, length)
	b.root = joinTrees(left, right)
}

func clampOffset(offset, max int) int {
	if offset < 0 {
		return 0
	}
	if offset > max {
		return max
	}
	return offset
}

func canCoalesceOp(prev, cur editOp) bool {
	if prev.kind != cur.kind {
		return false
	}
	// Don't coalesce multi-line edits or large pastes; coalesce single-rune typing/deletion.
	if strings.ContainsRune(cur.text, '\n') || strings.ContainsRune(prev.text, '\n') {
		return false
	}
	if utf8.RuneCountInString(cur.text) != 1 {
		return false
	}
	switch cur.kind {
	case editInsert:
		return cur.offset == prev.offset+len(prev.text)
	case editDelete:
		// Backward delete (backspace) or forward delete (C-d).
		return cur.offset+len(cur.text) == prev.offset || cur.offset == prev.offset
	default:
		return false
	}
}

func (b *Buffer) trimANSIStylesAfterDelete(startLine, startCol int) {
	if b.Len() == 0 {
		b.ansiStyles = nil
		return
	}
	if startLine < 0 || startLine >= len(b.ansiStyles) {
		return
	}
	lineLen := b.LineLen(startLine)
	maxEnd := startCol
	if lineLen < maxEnd {
		maxEnd = lineLen
	}
	if maxEnd < 0 {
		maxEnd = 0
	}
	b.ansiStyles = b.ansiStyles[:startLine+1]
	if spans := b.ansiStyles[startLine]; len(spans) > 0 {
		kept := spans[:0]
		for _, sp := range spans {
			if sp.Start >= maxEnd {
				break
			}
			if sp.End > maxEnd {
				sp.End = maxEnd
			}
			if sp.End > sp.Start {
				kept = append(kept, sp)
			}
		}
		b.ansiStyles[startLine] = kept
	}
}

func (b *Buffer) recordEdit(op editOp, revBefore, revAfter uint64) {
	b.redoStack = b.redoStack[:0]
	if b.groupDepth > 0 && b.activeGroup != nil {
		b.activeGroup.ops = append(b.activeGroup.ops, op)
		b.activeGroup.revisionAfter = revAfter
		return
	}
	if !b.coalesceBreak && len(b.undoStack) > 0 {
		top := &b.undoStack[len(b.undoStack)-1]
		if top.coalesceable && len(top.ops) > 0 && canCoalesceOp(top.ops[len(top.ops)-1], op) {
			top.ops = append(top.ops, op)
			top.revisionAfter = revAfter
			return
		}
	}
	coalesceable := !strings.ContainsRune(op.text, '\n') && utf8.RuneCountInString(op.text) == 1
	b.undoStack = append(b.undoStack, undoGroup{
		ops:            []editOp{op},
		revisionBefore: revBefore,
		revisionAfter:  revAfter,
		coalesceable:   coalesceable,
	})
	b.coalesceBreak = !coalesceable
}

// BeginUndoGroup starts an explicit undo group. Nested calls are supported.
func (b *Buffer) BeginUndoGroup() {
	if b.groupDepth == 0 {
		b.coalesceBreak = true
		b.activeGroup = &undoGroup{
			revisionBefore: b.revision,
			revisionAfter:  b.revision,
		}
	}
	b.groupDepth++
}

// EndUndoGroup finishes an explicit undo group and pushes it if non-empty.
func (b *Buffer) EndUndoGroup() {
	if b.groupDepth <= 0 {
		return
	}
	b.groupDepth--
	if b.groupDepth == 0 {
		if b.activeGroup != nil && len(b.activeGroup.ops) > 0 {
			b.undoStack = append(b.undoStack, *b.activeGroup)
		}
		b.activeGroup = nil
		b.coalesceBreak = true
	}
}

// BreakUndoBoundary prevents the next edit from coalescing into the previous undo group.
func (b *Buffer) BreakUndoBoundary() {
	b.coalesceBreak = true
}

func (b *Buffer) applyRawInsert(offset int, text string) {
	var insertLine int
	var atLineStart bool
	if len(b.InlineImages) > 0 && strings.ContainsRune(text, '\n') {
		insertLine = b.OffsetToLine(offset)
		atLineStart = offset == b.LineStartOffset(insertLine)
	}
	b.insertRaw(offset, text)
	b.shiftMathOverlaysForInsert(offset, len(text))
	if len(b.InlineImages) > 0 {
		b.shiftInlineImagesForInsert(insertLine, atLineStart, text)
	}
}

func (b *Buffer) applyRawDelete(offset, length int, deleted string) {
	if len(b.InlineImages) > 0 && strings.ContainsRune(deleted, '\n') {
		b.shiftInlineImagesForDelete(offset, length, deleted)
	}
	b.deleteRaw(offset, length)
	b.shiftMathOverlaysForDelete(offset, length)
}

// Insert inserts text at byte offset (clamped to [0, Len()]).
// No-op when the buffer is read-only.
func (b *Buffer) Insert(offset int, text string) {
	if b.readOnly || len(text) == 0 {
		return
	}
	offset = clampOffset(offset, b.Len())
	pointBefore := b.point
	markBefore, markActiveBefore := b.mark, b.markActive
	revBefore := b.revision

	b.applyRawInsert(offset, text)

	n := len(text)
	if offset <= b.point {
		b.point += n
	}
	if b.markActive && offset < b.mark {
		b.mark += n
	}
	b.goalCol = -1
	b.nextRevision++
	b.revision = b.nextRevision

	b.recordEdit(editOp{
		kind:             editInsert,
		offset:           offset,
		text:             text,
		pointBefore:      pointBefore,
		pointAfter:       b.point,
		markBefore:       markBefore,
		markActiveBefore: markActiveBefore,
		markAfter:        b.mark,
		markActiveAfter:  b.markActive,
	}, revBefore, b.revision)
}

// Delete removes length bytes starting at byte offset (clamped to buffer bounds).
// No-op when the buffer is read-only.
func (b *Buffer) Delete(offset, length int) {
	total := b.Len()
	if b.readOnly || length <= 0 || total == 0 {
		return
	}
	offset = clampOffset(offset, total)
	if offset+length > total {
		length = total - offset
	}
	if length <= 0 {
		return
	}

	deleted := b.ReadAt(offset, length)
	var delLine, delCol int
	hasANSI := len(b.ansiStyles) > 0
	if hasANSI {
		delLine = b.OffsetToLine(offset)
		delCol = offset - b.LineStartOffset(delLine)
	}
	pointBefore := b.point
	markBefore, markActiveBefore := b.mark, b.markActive
	revBefore := b.revision

	b.applyRawDelete(offset, length, deleted)
	if hasANSI {
		b.trimANSIStylesAfterDelete(delLine, delCol)
	}

	adjust := func(pos int) int {
		if pos >= offset+length {
			return pos - length
		}
		if pos > offset {
			return offset
		}
		return pos
	}
	b.point = adjust(b.point)
	if b.markActive {
		b.mark = adjust(b.mark)
	}
	b.goalCol = -1
	b.nextRevision++
	b.revision = b.nextRevision

	b.recordEdit(editOp{
		kind:             editDelete,
		offset:           offset,
		text:             deleted,
		pointBefore:      pointBefore,
		pointAfter:       b.point,
		markBefore:       markBefore,
		markActiveBefore: markActiveBefore,
		markAfter:        b.mark,
		markActiveAfter:  b.markActive,
	}, revBefore, b.revision)
}

// CanUndo reports whether an undo operation is available.
func (b *Buffer) CanUndo() bool { return len(b.undoStack) > 0 }

// CanRedo reports whether a redo operation is available.
func (b *Buffer) CanRedo() bool { return len(b.redoStack) > 0 }

// Undo reverts the most recent undo group. Returns false if nothing to undo or read-only.
func (b *Buffer) Undo() bool {
	if b.readOnly {
		return false
	}
	if b.groupDepth > 0 && b.activeGroup != nil && len(b.activeGroup.ops) > 0 {
		b.undoStack = append(b.undoStack, *b.activeGroup)
		b.activeGroup = nil
		b.groupDepth = 0
	}
	if len(b.undoStack) == 0 {
		return false
	}
	group := b.undoStack[len(b.undoStack)-1]
	b.undoStack = b.undoStack[:len(b.undoStack)-1]

	for i := len(group.ops) - 1; i >= 0; i-- {
		op := group.ops[i]
		switch op.kind {
		case editInsert:
			b.applyRawDelete(op.offset, len(op.text), op.text)
		case editDelete:
			b.applyRawInsert(op.offset, op.text)
		}
	}
	first := group.ops[0]
	b.point = clampOffset(first.pointBefore, b.Len())
	b.mark = clampOffset(first.markBefore, b.Len())
	b.markActive = first.markActiveBefore
	b.revision = group.revisionBefore
	b.goalCol = -1
	b.coalesceBreak = true

	b.redoStack = append(b.redoStack, group)
	return true
}

// Redo reapplies the most recently undone group. Returns false if nothing to redo or read-only.
func (b *Buffer) Redo() bool {
	if b.readOnly || len(b.redoStack) == 0 {
		return false
	}
	group := b.redoStack[len(b.redoStack)-1]
	b.redoStack = b.redoStack[:len(b.redoStack)-1]

	for _, op := range group.ops {
		switch op.kind {
		case editInsert:
			b.applyRawInsert(op.offset, op.text)
		case editDelete:
			b.applyRawDelete(op.offset, len(op.text), op.text)
		}
	}
	last := group.ops[len(group.ops)-1]
	b.point = clampOffset(last.pointAfter, b.Len())
	b.mark = clampOffset(last.markAfter, b.Len())
	b.markActive = last.markActiveAfter
	b.revision = group.revisionAfter
	b.goalCol = -1
	b.coalesceBreak = true

	b.undoStack = append(b.undoStack, group)
	return true
}

// LineStartOffset returns the byte offset of the start of 0-based line n in O(log P).
func (b *Buffer) LineStartOffset(line int) int {
	if line <= 0 || b.root == nil {
		return 0
	}
	totalLFs := nodeLFs(b.root)
	if line > totalLFs {
		return b.Len()
	}
	cur := b.root
	docOffset := 0
	rem := line - 1
	for cur != nil {
		leftLFs := nodeLFs(cur.left)
		if rem < leftLFs {
			cur = cur.left
		} else if rem < leftLFs+cur.lfCount {
			docOffset += nodeBytes(cur.left)
			localLF := rem - leftLFs
			lfs := b.lineStarts(cur.source)
			lfBufPos := lfs[cur.lfIndex+localLF]
			return docOffset + (lfBufPos - cur.offset) + 1
		} else {
			docOffset += nodeBytes(cur.left) + cur.length
			rem -= leftLFs + cur.lfCount
			cur = cur.right
		}
	}
	return b.Len()
}

// LineBounds returns the byte offset range [start, end) of 0-based line n,
// excluding any trailing '\n'.
func (b *Buffer) LineBounds(line int) (start, end int) {
	total := b.LineCount()
	if line < 0 || line >= total {
		return 0, 0
	}
	start = b.LineStartOffset(line)
	if line == total-1 {
		end = b.Len()
	} else {
		end = b.LineStartOffset(line+1) - 1
	}
	return start, end
}

// LineLen returns the byte length of 0-based line n (excluding '\n') in O(log P).
func (b *Buffer) LineLen(line int) int {
	start, end := b.LineBounds(line)
	return end - start
}

// ForEachChunk invokes fn for each contiguous backing-buffer slice overlapping
// [startOffset, endOffset) without copying bytes. Returning false stops iteration.
func (b *Buffer) ForEachChunk(startOffset, endOffset int, fn func(chunk []byte) bool) {
	total := b.Len()
	if startOffset < 0 {
		startOffset = 0
	}
	if endOffset > total {
		endOffset = total
	}
	if startOffset >= endOffset || b.root == nil {
		return
	}
	b.visitChunks(b.root, 0, startOffset, endOffset, fn)
}

func (b *Buffer) visitChunks(n *pieceNode, nodeStart, startOff, endOff int, fn func([]byte) bool) bool {
	if n == nil {
		return true
	}
	nodeEnd := nodeStart + n.subtreeBytes
	if nodeEnd <= startOff || nodeStart >= endOff {
		return true
	}
	leftBytes := nodeBytes(n.left)
	if n.left != nil && startOff < nodeStart+leftBytes {
		if !b.visitChunks(n.left, nodeStart, startOff, endOff, fn) {
			return false
		}
	}
	pieceStart := nodeStart + leftBytes
	pieceEnd := pieceStart + n.length
	if startOff < pieceEnd && endOff > pieceStart {
		lo := startOff - pieceStart
		if lo < 0 {
			lo = 0
		}
		hi := endOff - pieceStart
		if hi > n.length {
			hi = n.length
		}
		backing := b.backing(n.source)
		if !fn(backing[n.offset+lo : n.offset+hi]) {
			return false
		}
	}
	if n.right != nil && endOff > pieceEnd {
		if !b.visitChunks(n.right, pieceEnd, startOff, endOff, fn) {
			return false
		}
	}
	return true
}

// ReadBytes appends bytes in [offset, offset+length) into dst and returns the result.
func (b *Buffer) ReadBytes(offset, length int, dst []byte) []byte {
	if length <= 0 {
		return dst
	}
	total := b.Len()
	offset = clampOffset(offset, total)
	end := offset + length
	if end > total {
		end = total
	}
	if cap(dst)-len(dst) < end-offset {
		grown := make([]byte, len(dst), len(dst)+(end-offset))
		copy(grown, dst)
		dst = grown
	}
	b.ForEachChunk(offset, end, func(chunk []byte) bool {
		dst = append(dst, chunk...)
		return true
	})
	return dst
}

// ReadAt returns the substring covering byte range [offset, offset+length).
func (b *Buffer) ReadAt(offset, length int) string {
	if length <= 0 {
		return ""
	}
	total := b.Len()
	offset = clampOffset(offset, total)
	end := offset + length
	if end > total {
		end = total
	}
	if end <= offset {
		return ""
	}
	var sb strings.Builder
	sb.Grow(end - offset)
	b.ForEachChunk(offset, end, func(chunk []byte) bool {
		sb.Write(chunk)
		return true
	})
	return sb.String()
}

// Text returns the full buffer contents as a string.
func (b *Buffer) Text() string {
	return b.ReadAt(0, b.Len())
}

// Line returns the text of 0-based line n without its trailing '\n'.
func (b *Buffer) Line(n int) string {
	start, end := b.LineBounds(n)
	if end <= start {
		return ""
	}
	return b.ReadAt(start, end-start)
}

// LineRange returns the lines in half-open range [start, end) without trailing '\n'.
func (b *Buffer) LineRange(start, end int) []string {
	total := b.LineCount()
	if start < 0 {
		start = 0
	}
	if end > total {
		end = total
	}
	if start >= end {
		return nil
	}
	startOff := b.LineStartOffset(start)
	var endOff int
	if end >= total {
		endOff = b.Len()
	} else {
		endOff = b.LineStartOffset(end) - 1
	}
	lines := make([]string, 0, end-start)
	var cur strings.Builder
	b.ForEachChunk(startOff, endOff, func(chunk []byte) bool {
		for len(chunk) > 0 {
			idx := bytes.IndexByte(chunk, '\n')
			if idx < 0 {
				cur.Write(chunk)
				break
			}
			cur.Write(chunk[:idx])
			lines = append(lines, cur.String())
			cur.Reset()
			chunk = chunk[idx+1:]
		}
		return true
	})
	lines = append(lines, cur.String())
	return lines
}

// OffsetToLine returns the 0-based line number containing byte offset in O(log P).
func (b *Buffer) OffsetToLine(offset int) int {
	total := b.Len()
	offset = clampOffset(offset, total)
	if offset == 0 || b.root == nil {
		return 0
	}
	if offset == total {
		return nodeLFs(b.root)
	}
	cur := b.root
	rem := offset
	line := 0
	for cur != nil {
		leftBytes := nodeBytes(cur.left)
		if rem < leftBytes {
			cur = cur.left
		} else if rem < leftBytes+cur.length {
			line += nodeLFs(cur.left)
			rel := rem - leftBytes
			bufPos := cur.offset + rel
			lfs := b.lineStarts(cur.source)
			line += sort.Search(cur.lfCount, func(i int) bool {
				return lfs[cur.lfIndex+i] >= bufPos
			})
			return line
		} else {
			line += nodeLFs(cur.left) + cur.lfCount
			rem -= leftBytes + cur.length
			cur = cur.right
		}
	}
	return line
}

// OffsetToLineCol converts a byte offset to 0-based (line, runeCol), UTF-8 rune-aware.
func (b *Buffer) OffsetToLineCol(offset int) (line, col int) {
	offset = clampOffset(offset, b.Len())
	line = b.OffsetToLine(offset)
	lineStart := b.LineStartOffset(line)
	if offset <= lineStart {
		return line, 0
	}
	// Count UTF-8 runes across chunks in [lineStart, offset) handling split runes safely.
	var tail [utf8.UTFMax]byte
	tailLen := 0
	b.ForEachChunk(lineStart, offset, func(chunk []byte) bool {
		if tailLen > 0 {
			// Finish partial multi-byte rune from previous chunk.
			for len(chunk) > 0 && tailLen < utf8.UTFMax {
				tail[tailLen] = chunk[0]
				tailLen++
				chunk = chunk[1:]
				if utf8.FullRune(tail[:tailLen]) {
					_, sz := utf8.DecodeRune(tail[:tailLen])
					col++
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
				// Fast scan ASCII prefix.
				i := 0
				for i < len(chunk) && chunk[i] < utf8.RuneSelf {
					i++
				}
				col += i
				chunk = chunk[i:]
				continue
			}
			if !utf8.FullRune(chunk) {
				tailLen = copy(tail[:], chunk)
				break
			}
			_, sz := utf8.DecodeRune(chunk)
			col++
			chunk = chunk[sz:]
		}
		return true
	})
	// Note: if offset landed mid-rune, trailing incomplete bytes do not add an extra rune.
	return line, col
}

// LineColToOffset converts a 0-based (line, runeCol) to a byte offset, UTF-8 rune-aware.
func (b *Buffer) LineColToOffset(line, col int) int {
	total := b.LineCount()
	if line < 0 {
		line = 0
	}
	if line >= total {
		line = total - 1
	}
	start, end := b.LineBounds(line)
	if col <= 0 || start >= end {
		return start
	}
	offset := start
	remaining := col
	var tail [utf8.UTFMax]byte
	tailLen := 0

	b.ForEachChunk(start, end, func(chunk []byte) bool {
		if tailLen > 0 {
			for len(chunk) > 0 && remaining > 0 && tailLen < utf8.UTFMax {
				tail[tailLen] = chunk[0]
				tailLen++
				chunk = chunk[1:]
				if utf8.FullRune(tail[:tailLen]) {
					_, sz := utf8.DecodeRune(tail[:tailLen])
					offset += sz
					remaining--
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
		for len(chunk) > 0 && remaining > 0 {
			if chunk[0] < utf8.RuneSelf {
				i := 0
				for i < len(chunk) && i < remaining && chunk[i] < utf8.RuneSelf {
					i++
				}
				offset += i
				remaining -= i
				chunk = chunk[i:]
				continue
			}
			if !utf8.FullRune(chunk) {
				tailLen = copy(tail[:], chunk)
				break
			}
			_, sz := utf8.DecodeRune(chunk)
			offset += sz
			remaining--
			chunk = chunk[sz:]
		}
		return remaining > 0
	})
	if offset > end {
		offset = end
	}
	return offset
}

func (b *Buffer) byteAt(offset int) (byte, bool) {
	if offset < 0 || offset >= b.Len() {
		return 0, false
	}
	var out byte
	found := false
	b.ForEachChunk(offset, offset+1, func(chunk []byte) bool {
		if len(chunk) > 0 {
			out = chunk[0]
			found = true
		}
		return false
	})
	return out, found
}

// snapToRuneStart adjusts offset backward if it points at a UTF-8 continuation byte.
func (b *Buffer) snapToRuneStart(offset int) int {
	offset = clampOffset(offset, b.Len())
	if offset == 0 || offset == b.Len() {
		return offset
	}
	for steps := 0; steps < utf8.UTFMax-1 && offset > 0; steps++ {
		c, ok := b.byteAt(offset)
		if !ok || utf8.RuneStart(c) {
			break
		}
		offset--
	}
	return offset
}

// Point returns the current cursor byte offset.
func (b *Buffer) Point() int { return b.point }

// SetPoint moves the cursor to offset (clamped to [0, Len()] and snapped to a UTF-8 rune start).
func (b *Buffer) SetPoint(offset int) {
	b.point = b.snapToRuneStart(offset)
	b.goalCol = -1
	b.coalesceBreak = true
}

// GoalCol returns the sticky target column for consecutive vertical moves (-1 when unset).
func (b *Buffer) GoalCol() int { return b.goalCol }

// SetPointPreservingGoal moves the cursor to offset while setting/preserving sticky goalCol.
func (b *Buffer) SetPointPreservingGoal(offset, goal int) {
	b.point = b.snapToRuneStart(offset)
	b.goalCol = goal
	b.coalesceBreak = true
}

// Mark returns the mark byte offset and whether the mark is currently active.
func (b *Buffer) Mark() (int, bool) {
	if !b.markActive {
		return 0, false
	}
	return b.mark, true
}

// MarkActive reports whether the mark is currently set.
func (b *Buffer) MarkActive() bool { return b.markActive }

// SetMark sets and activates the mark at offset.
func (b *Buffer) SetMark(offset int) {
	b.mark = b.snapToRuneStart(offset)
	b.markActive = true
}

// ClearMark deactivates the mark.
func (b *Buffer) ClearMark() {
	b.markActive = false
	b.mark = 0
}

// Region returns the ordered byte range [start, end) between Point and Mark if Mark is active.
func (b *Buffer) Region() (start, end int, ok bool) {
	if !b.markActive {
		return 0, 0, false
	}
	if b.mark <= b.point {
		return b.mark, b.point, true
	}
	return b.point, b.mark, true
}

// RegionText returns the text between Point and Mark, or "" if Mark is inactive.
func (b *Buffer) RegionText() string {
	start, end, ok := b.Region()
	if !ok || end <= start {
		return ""
	}
	return b.ReadAt(start, end-start)
}

func (b *Buffer) nextRuneOffset(offset int) int {
	total := b.Len()
	if offset >= total {
		return total
	}
	var buf [utf8.UTFMax]byte
	raw := b.ReadBytes(offset, utf8.UTFMax, buf[:0])
	if len(raw) == 0 {
		return total
	}
	_, sz := utf8.DecodeRune(raw)
	if sz <= 0 {
		sz = 1
	}
	if offset+sz > total {
		return total
	}
	return offset + sz
}

func (b *Buffer) prevRuneOffset(offset int) int {
	if offset <= 0 {
		return 0
	}
	start := offset - utf8.UTFMax
	if start < 0 {
		start = 0
	}
	var buf [utf8.UTFMax]byte
	raw := b.ReadBytes(start, offset-start, buf[:0])
	if len(raw) == 0 {
		return 0
	}
	_, sz := utf8.DecodeLastRune(raw)
	if sz <= 0 {
		sz = 1
	}
	return offset - sz
}

// MoveChar moves Point forward (delta > 0) or backward (delta < 0) by delta UTF-8 runes.
func (b *Buffer) MoveChar(delta int) int {
	if delta > 0 {
		for i := 0; i < delta && b.point < b.Len(); i++ {
			b.point = b.nextRuneOffset(b.point)
		}
	} else if delta < 0 {
		for i := 0; i < -delta && b.point > 0; i++ {
			b.point = b.prevRuneOffset(b.point)
		}
	}
	b.goalCol = -1
	b.coalesceBreak = true
	return b.point
}

// MoveLine moves Point down (delta > 0) or up (delta < 0) by delta lines, preserving column.
func (b *Buffer) MoveLine(delta int) int {
	line, col := b.OffsetToLineCol(b.point)
	if b.goalCol < 0 {
		b.goalCol = col
	}
	targetLine := line + delta
	if targetLine < 0 {
		targetLine = 0
	}
	if maxLine := b.LineCount() - 1; targetLine > maxLine {
		targetLine = maxLine
	}
	b.point = b.LineColToOffset(targetLine, b.goalCol)
	b.coalesceBreak = true
	return b.point
}

// LineStart moves Point to the start of the current line (C-a).
func (b *Buffer) LineStart() int {
	line := b.OffsetToLine(b.point)
	b.point = b.LineStartOffset(line)
	b.goalCol = -1
	b.coalesceBreak = true
	return b.point
}

// LineEnd moves Point to the end of the current line before '\n' (C-e).
func (b *Buffer) LineEnd() int {
	line := b.OffsetToLine(b.point)
	_, end := b.LineBounds(line)
	b.point = end
	b.goalCol = -1
	b.coalesceBreak = true
	return b.point
}

// KillLine implements Emacs C-k: deletes from Point to end of line, or deletes the
// newline if Point is already at end of line. Returns the killed text.
func (b *Buffer) KillLine() string {
	if b.readOnly {
		return ""
	}
	total := b.Len()
	if b.point >= total {
		return ""
	}
	line := b.OffsetToLine(b.point)
	_, end := b.LineBounds(line)
	killLen := end - b.point
	if killLen == 0 {
		// At end of line: delete the '\n' if present.
		if ch, ok := b.byteAt(b.point); ok && ch == '\n' {
			killLen = 1
		}
	}
	if killLen <= 0 {
		return ""
	}
	b.BreakUndoBoundary()
	killed := b.ReadAt(b.point, killLen)
	b.Delete(b.point, killLen)
	b.BreakUndoBoundary()
	return killed
}

// DeleteForwardChar deletes one UTF-8 rune after Point (C-d) and returns it.
func (b *Buffer) DeleteForwardChar() string {
	if b.readOnly || b.point >= b.Len() {
		return ""
	}
	next := b.nextRuneOffset(b.point)
	deleted := b.ReadAt(b.point, next-b.point)
	b.Delete(b.point, next-b.point)
	return deleted
}

// DeleteBackwardChar deletes one UTF-8 rune before Point (DEL) and returns it.
func (b *Buffer) DeleteBackwardChar() string {
	if b.readOnly || b.point <= 0 {
		return ""
	}
	prev := b.prevRuneOffset(b.point)
	deleted := b.ReadAt(prev, b.point-prev)
	b.Delete(prev, b.point-prev)
	return deleted
}

// InsertChar inserts a single rune at Point. When OverwriteMode is enabled and r is not '\n',
// it replaces the next rune on the same line instead of inserting before it.
func (b *Buffer) InsertChar(r rune) {
	if b.readOnly {
		return
	}
	s := string(r)
	if b.overwriteMode && r != '\n' && b.point < b.Len() {
		if ch, ok := b.byteAt(b.point); ok && ch != '\n' {
			pos := b.point
			next := b.nextRuneOffset(pos)
			b.BeginUndoGroup()
			b.Delete(pos, next-pos)
			b.Insert(pos, s)
			b.EndUndoGroup()
			return
		}
	}
	b.Insert(b.point, s)
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}

func (b *Buffer) runeAt(offset int) (r rune, size int, ok bool) {
	total := b.Len()
	if offset < 0 || offset >= total {
		return 0, 0, false
	}
	var buf [utf8.UTFMax]byte
	raw := b.ReadBytes(offset, utf8.UTFMax, buf[:0])
	if len(raw) == 0 {
		return 0, 0, false
	}
	r, size = utf8.DecodeRune(raw)
	if size <= 0 {
		size = 1
	}
	return r, size, true
}

func (b *Buffer) prevRuneAt(offset int) (r rune, size int, ok bool) {
	if offset <= 0 {
		return 0, 0, false
	}
	start := offset - utf8.UTFMax
	if start < 0 {
		start = 0
	}
	var buf [utf8.UTFMax]byte
	raw := b.ReadBytes(start, offset-start, buf[:0])
	if len(raw) == 0 {
		return 0, 0, false
	}
	r, size = utf8.DecodeLastRune(raw)
	if size <= 0 {
		size = 1
	}
	return r, size, true
}

func (b *Buffer) forwardWordOffset(offset int) int {
	total := b.Len()
	pos := clampOffset(offset, total)
	// Skip non-word runes.
	for pos < total {
		r, sz, ok := b.runeAt(pos)
		if !ok || isWordRune(r) {
			break
		}
		pos += sz
	}
	// Consume word runes.
	for pos < total {
		r, sz, ok := b.runeAt(pos)
		if !ok || !isWordRune(r) {
			break
		}
		pos += sz
	}
	return pos
}

func (b *Buffer) backwardWordOffset(offset int) int {
	pos := clampOffset(offset, b.Len())
	// Skip non-word runes backward.
	for pos > 0 {
		r, sz, ok := b.prevRuneAt(pos)
		if !ok || isWordRune(r) {
			break
		}
		pos -= sz
	}
	// Consume word runes backward.
	for pos > 0 {
		r, sz, ok := b.prevRuneAt(pos)
		if !ok || !isWordRune(r) {
			break
		}
		pos -= sz
	}
	return pos
}

// ForwardWord moves Point forward to the end of the next Unicode word (M-f).
func (b *Buffer) ForwardWord() int {
	b.point = b.forwardWordOffset(b.point)
	b.goalCol = -1
	b.coalesceBreak = true
	return b.point
}

// BackwardWord moves Point backward to the start of the previous Unicode word (M-b).
func (b *Buffer) BackwardWord() int {
	b.point = b.backwardWordOffset(b.point)
	b.goalCol = -1
	b.coalesceBreak = true
	return b.point
}

// KillWord deletes from Point to the end of the next Unicode word (M-d) and returns the killed text.
func (b *Buffer) KillWord() string {
	if b.readOnly {
		return ""
	}
	start := b.point
	end := b.forwardWordOffset(start)
	if end <= start {
		return ""
	}
	b.BreakUndoBoundary()
	killed := b.ReadAt(start, end-start)
	b.Delete(start, end-start)
	b.BreakUndoBoundary()
	return killed
}

// BackwardKillWord deletes from the start of the previous Unicode word to Point (M-DEL / C-DEL)
// and returns the killed text.
func (b *Buffer) BackwardKillWord() string {
	return b.BackwardKillWordWithin(0)
}

// BackwardKillWordWithin deletes from max(minOffset, prevWordStart) to Point
// and returns the killed text.
func (b *Buffer) BackwardKillWordWithin(minOffset int) string {
	if b.readOnly {
		return ""
	}
	if minOffset < 0 {
		minOffset = 0
	}
	end := b.point
	if end <= minOffset {
		return ""
	}
	start := b.backwardWordOffset(end)
	if start < minOffset {
		start = minOffset
	}
	if start >= end {
		return ""
	}
	b.BreakUndoBoundary()
	killed := b.ReadAt(start, end-start)
	b.Delete(start, end-start)
	b.BreakUndoBoundary()
	return killed
}

// MarkWord sets or extends Mark forward by one Unicode word without moving Point (M-e / M-@),
// returning the ordered byte range [start, end).
func (b *Buffer) MarkWord() (start, end int) {
	return b.MarkWordN(1, false)
}

// MarkWordN sets or extends Mark by n Unicode words without moving Point,
// returning the ordered byte range [start, end). When Mark is already active and
// either forceExtend is true or Mark is already on the same side of Point as n,
// it extends from the current Mark position instead of restarting from Point.
func (b *Buffer) MarkWordN(n int, forceExtend bool) (start, end int) {
	if n == 0 {
		if !b.markActive {
			b.SetMark(b.point)
		}
		s, e, _ := b.Region()
		return s, e
	}
	extend := b.markActive && (forceExtend || (n > 0 && b.mark >= b.point) || (n < 0 && b.mark <= b.point))
	pos := b.point
	if extend {
		pos = b.mark
	}
	if n > 0 {
		for i := 0; i < n; i++ {
			pos = b.forwardWordOffset(pos)
		}
	} else {
		for i := 0; i < -n; i++ {
			pos = b.backwardWordOffset(pos)
		}
	}
	b.SetMark(pos)
	s, e, _ := b.Region()
	return s, e
}

// KillWholeLine deletes the entire current line including its trailing newline if present.
func (b *Buffer) KillWholeLine() string {
	if b.readOnly {
		return ""
	}
	line := b.OffsetToLine(b.point)
	start, end := b.LineBounds(line)
	if ch, ok := b.byteAt(end); ok && ch == '\n' {
		end++
	}
	if end <= start {
		return ""
	}
	b.BreakUndoBoundary()
	killed := b.ReadAt(start, end-start)
	b.Delete(start, end-start)
	b.point = clampOffset(start, b.Len())
	b.goalCol = -1
	b.BreakUndoBoundary()
	return killed
}

// BackToIndentation moves Point to the first non-whitespace character on the current line (M-m).
func (b *Buffer) BackToIndentation() int {
	line := b.OffsetToLine(b.point)
	start, end := b.LineBounds(line)
	pos := start
	for pos < end {
		r, sz, ok := b.runeAt(pos)
		if !ok || !unicode.IsSpace(r) {
			break
		}
		pos += sz
	}
	b.point = pos
	b.goalCol = -1
	b.coalesceBreak = true
	return b.point
}

// BufferStart moves Point to the beginning of the buffer (M-<).
func (b *Buffer) BufferStart() int {
	b.point = 0
	b.goalCol = -1
	b.coalesceBreak = true
	return 0
}

// BufferEnd moves Point to the end of the buffer (M->).
func (b *Buffer) BufferEnd() int {
	b.point = b.Len()
	b.goalCol = -1
	b.coalesceBreak = true
	return b.point
}

// CountLinesInRange returns the number of lines spanned by the byte range [start, end)
// (following Emacs count-lines semantics) in O(log P) time.
func (b *Buffer) CountLinesInRange(start, end int) int {
	total := b.Len()
	start = clampOffset(start, total)
	end = clampOffset(end, total)
	if start > end {
		start, end = end, start
	}
	if start == end {
		return 0
	}
	lines := b.OffsetToLine(end) - b.OffsetToLine(start)
	if ch, ok := b.byteAt(end - 1); !ok || ch != '\n' {
		lines++
	}
	return lines
}

func (b *Buffer) transformRange(start, end int, fn func(string) string) bool {
	if b.readOnly {
		return false
	}
	total := b.Len()
	start = clampOffset(start, total)
	end = clampOffset(end, total)
	if start > end {
		start, end = end, start
	}
	start = b.snapToRuneStart(start)
	end = b.snapToRuneStart(end)
	if end <= start {
		return false
	}
	orig := b.ReadAt(start, end-start)
	next := fn(orig)
	if next == orig {
		return false
	}
	b.BeginUndoGroup()
	b.Delete(start, end-start)
	b.Insert(start, next)
	b.EndUndoGroup()
	return true
}

// UpcaseRange converts all runes in [start, end) to uppercase in a single undo group.
func (b *Buffer) UpcaseRange(start, end int) bool {
	return b.transformRange(start, end, strings.ToUpper)
}

// DowncaseRange converts all runes in [start, end) to lowercase in a single undo group.
func (b *Buffer) DowncaseRange(start, end int) bool {
	return b.transformRange(start, end, strings.ToLower)
}

// CapitalizeRange capitalizes the first rune of each Unicode word in [start, end)
// and lowercases the remaining word runes, in a single undo group.
func (b *Buffer) CapitalizeRange(start, end int) bool {
	return b.transformRange(start, end, func(s string) string {
		var sb strings.Builder
		sb.Grow(len(s))
		inWord := false
		for _, r := range s {
			if isWordRune(r) {
				if !inWord {
					sb.WriteRune(unicode.ToTitle(r))
					inWord = true
				} else {
					sb.WriteRune(unicode.ToLower(r))
				}
			} else {
				sb.WriteRune(r)
				inWord = false
			}
		}
		return sb.String()
	})
}
