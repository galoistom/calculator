package scheme

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/fnv"
	"math"
	"math/big"
	"os"
	"path/filepath"
)

const (
	sbcMagic           = "CSBC"
	sbcVersion  uint32 = 3
	sbcHeader          = 4 + 4 + 8 // magic (4) + version (4) + sourceHash (8)
	sbcMaxDepth        = 1024
)

const (
	sbcTagNil byte = iota + 1
	sbcTagBool
	sbcTagExactNumber
	sbcTagInexactNumber
	sbcTagChar
	sbcTagString
	sbcTagSymbol
	sbcTagPair
	sbcTagVector
	sbcTagSyntaxConst
)

// HashSBCSource returns the deterministic FNV-1a 64-bit hash of source.
func HashSBCSource(source string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(source))
	return h.Sum64()
}

// EncodeVMChunk serializes chunk and sourceHash into the compact CSBC binary format.
// It uses pure Go encoding/binary with no reflection or external dependencies (WASM-safe).
func EncodeVMChunk(chunk *VMChunk, sourceHash uint64) ([]byte, error) {
	if chunk == nil || chunk.main == nil {
		return nil, errors.New("sbc: cannot encode nil VMChunk or main proto")
	}

	var w sbcWriter
	w.buf = make([]byte, 0, 256)
	w.buf = append(w.buf, sbcMagic...)
	w.writeUint32(sbcVersion)
	w.writeUint64(sourceHash)

	// Globals
	w.writeUvarint(uint64(len(chunk.globals)))
	for _, sym := range chunk.globals {
		if err := w.writeSymbol(sym); err != nil {
			return nil, fmt.Errorf("sbc: global symbol: %w", err)
		}
	}

	// FastOps
	w.writeUvarint(uint64(len(chunk.fastOps)))
	for _, op := range chunk.fastOps {
		w.writeByte(byte(op))
	}

	// Main proto (recursively includes nested protos)
	if err := w.writeProto(chunk.main, 0); err != nil {
		return nil, err
	}
	return w.buf, nil
}

// DecodeVMChunk deserializes a CSBC binary payload back into a VMChunk.
// It validates the magic bytes, format version, and (when expectedSourceHash != 0)
// the embedded source hash.
func DecodeVMChunk(data []byte, expectedSourceHash uint64) (*VMChunk, error) {
	if len(data) < sbcHeader {
		return nil, fmt.Errorf("sbc: truncated header (%d bytes, want at least %d)", len(data), sbcHeader)
	}
	if string(data[:4]) != sbcMagic {
		return nil, fmt.Errorf("sbc: invalid magic %q, want %q", string(data[:4]), sbcMagic)
	}
	r := sbcReader{data: data, pos: 4}
	version, err := r.readUint32()
	if err != nil {
		return nil, err
	}
	if version != sbcVersion {
		return nil, fmt.Errorf("sbc: unsupported version %d (want %d)", version, sbcVersion)
	}
	sourceHash, err := r.readUint64()
	if err != nil {
		return nil, err
	}
	if expectedSourceHash != 0 && sourceHash != expectedSourceHash {
		return nil, fmt.Errorf("sbc: source hash mismatch (got %#016x, want %#016x)", sourceHash, expectedSourceHash)
	}

	chunk := &VMChunk{}

	// Globals
	numGlobals, err := r.readCount(1)
	if err != nil {
		return nil, fmt.Errorf("sbc: globals count: %w", err)
	}
	chunk.globals = make([]Symbol, numGlobals)
	for i := range chunk.globals {
		sym, err := r.readSymbol()
		if err != nil {
			return nil, fmt.Errorf("sbc: global[%d]: %w", i, err)
		}
		chunk.globals[i] = sym
	}

	// FastOps
	numFastOps, err := r.readCount(1)
	if err != nil {
		return nil, fmt.Errorf("sbc: fastOps count: %w", err)
	}
	chunk.fastOps = make([]fastOpKind, numFastOps)
	for i := range chunk.fastOps {
		b, err := r.readByte()
		if err != nil {
			return nil, fmt.Errorf("sbc: fastOps[%d]: %w", i, err)
		}
		if fastOpKind(b) > fastLastOp {
			return nil, fmt.Errorf("sbc: invalid fastOpKind %d at index %d", b, i)
		}
		chunk.fastOps[i] = fastOpKind(b)
	}

	// Main proto
	mainProto, err := r.readProto(chunk, 0)
	if err != nil {
		return nil, err
	}
	if r.pos != len(r.data) {
		return nil, fmt.Errorf("sbc: %d unexpected trailing bytes", len(r.data)-r.pos)
	}
	chunk.main = mainProto
	return chunk, nil
}

// LoadSBCCache reads and validates a cached .sbc file for source.
// Returns (nil, false) on any missing file, corruption, version mismatch, or hash mismatch.
func LoadSBCCache(cachePath, source string) (*VMChunk, bool) {
	if cachePath == "" {
		return nil, false
	}
	data, err := os.ReadFile(cachePath)
	if err != nil {
		return nil, false
	}
	chunk, err := DecodeVMChunk(data, HashSBCSource(source))
	if err != nil {
		return nil, false
	}
	return chunk, true
}

// SaveSBCCache atomically writes chunk to cachePath keyed by HashSBCSource(source).
func SaveSBCCache(cachePath, source string, chunk *VMChunk) error {
	if cachePath == "" {
		return errors.New("sbc: empty cache path")
	}
	data, err := EncodeVMChunk(chunk, HashSBCSource(source))
	if err != nil {
		return err
	}
	dir := filepath.Dir(cachePath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".sbc-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, cachePath); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// sbcWriter appends little-endian binary values into buf.
type sbcWriter struct {
	buf []byte
}

func (w *sbcWriter) writeByte(b byte) {
	w.buf = append(w.buf, b)
}

func (w *sbcWriter) writeBool(v bool) {
	if v {
		w.buf = append(w.buf, 1)
	} else {
		w.buf = append(w.buf, 0)
	}
}

func (w *sbcWriter) writeUint16(v uint16) {
	var b [2]byte
	binary.LittleEndian.PutUint16(b[:], v)
	w.buf = append(w.buf, b[:]...)
}

func (w *sbcWriter) writeUint32(v uint32) {
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], v)
	w.buf = append(w.buf, b[:]...)
}

func (w *sbcWriter) writeUint64(v uint64) {
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], v)
	w.buf = append(w.buf, b[:]...)
}

func (w *sbcWriter) writeUvarint(v uint64) {
	var b [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(b[:], v)
	w.buf = append(w.buf, b[:n]...)
}

func (w *sbcWriter) writeVarint(v int64) {
	var b [binary.MaxVarintLen64]byte
	n := binary.PutVarint(b[:], v)
	w.buf = append(w.buf, b[:n]...)
}

func (w *sbcWriter) writeString(s string) {
	w.writeUvarint(uint64(len(s)))
	w.buf = append(w.buf, s...)
}

func (w *sbcWriter) writeBytes(p []byte) {
	w.writeUvarint(uint64(len(p)))
	w.buf = append(w.buf, p...)
}

func (w *sbcWriter) writeSymbol(s Symbol) error {
	if s.mark != nil {
		return fmt.Errorf("unsupported marked symbol %q", s.content)
	}
	w.writeString(s.content)
	return nil
}

func (w *sbcWriter) writeBigInt(i *big.Int) {
	if i == nil || i.Sign() == 0 {
		w.writeByte(0)
		return
	}
	if i.Sign() < 0 {
		w.writeByte(2)
	} else {
		w.writeByte(1)
	}
	w.writeBytes(i.Bytes())
}

func (w *sbcWriter) writeOrigin(o *Origin, depth int) error {
	if depth > sbcMaxDepth {
		return errors.New("sbc: origin nesting exceeds maximum depth")
	}
	if o == nil {
		w.writeBool(false)
		return nil
	}
	w.writeBool(true)
	w.writeString(o.Span.File)
	w.writeVarint(int64(o.Span.Line))
	w.writeVarint(int64(o.Span.Column))
	w.writeVarint(int64(o.Span.Offset))
	w.writeVarint(int64(o.Span.Length))
	w.writeUvarint(uint64(len(o.Macros)))
	for _, m := range o.Macros {
		w.writeString(m)
	}
	w.writeUvarint(uint64(len(o.children)))
	for _, child := range o.children {
		if err := w.writeOrigin(child, depth+1); err != nil {
			return err
		}
	}
	return nil
}

func (w *sbcWriter) writeProto(p *VMProto, depth int) error {
	if depth > sbcMaxDepth {
		return errors.New("sbc: proto nesting exceeds maximum depth")
	}
	if p == nil {
		return errors.New("sbc: cannot encode nil VMProto")
	}
	w.writeString(p.name)
	w.writeVarint(int64(p.arity))
	w.writeBool(p.hasRest)
	w.writeVarint(int64(p.numLocals))
	w.writeVarint(int64(p.maxStack))

	w.writeUvarint(uint64(len(p.code)))
	for _, inst := range p.code {
		w.writeUint32(inst)
	}

	w.writeUvarint(uint64(len(p.consts)))
	for i, c := range p.consts {
		if err := w.writeExpr(c, 0); err != nil {
			return fmt.Errorf("sbc: proto %q const[%d]: %w", p.name, i, err)
		}
	}

	w.writeUvarint(uint64(len(p.protos)))
	for _, sub := range p.protos {
		if err := w.writeProto(sub, depth+1); err != nil {
			return err
		}
	}

	w.writeUvarint(uint64(len(p.upvalues)))
	for _, uv := range p.upvalues {
		w.writeBool(uv.isLocal)
		w.writeUint16(uv.index)
	}

	w.writeUvarint(uint64(len(p.flatUpvals)))
	for _, fv := range p.flatUpvals {
		w.writeBool(fv.isLocal)
		w.writeUint16(fv.index)
	}

	w.writeUvarint(uint64(len(p.localNames)))
	for _, name := range p.localNames {
		w.writeString(name)
	}

	w.writeUvarint(uint64(len(p.upvalNames)))
	for _, name := range p.upvalNames {
		w.writeString(name)
	}

	w.writeUvarint(uint64(len(p.flatNames)))
	for _, name := range p.flatNames {
		w.writeString(name)
	}

	w.writeUvarint(uint64(len(p.typedOps)))
	for _, op := range p.typedOps {
		w.writeByte(byte(op))
	}
	return nil
}

func (w *sbcWriter) writeExpr(e Expr, depth int) error {
	if depth > sbcMaxDepth {
		return errors.New("sbc: constant nesting exceeds maximum depth (possible cycle)")
	}
	switch v := e.(type) {
	case Nil:
		w.writeByte(sbcTagNil)
	case Boolean:
		w.writeByte(sbcTagBool)
		w.writeBool(bool(v))
	case Number:
		if v.exact() {
			w.writeByte(sbcTagExactNumber)
			w.writeBigInt(v.re.Num())
			w.writeBigInt(v.re.Denom())
			w.writeBigInt(v.im.Num())
			w.writeBigInt(v.im.Denom())
		} else {
			w.writeByte(sbcTagInexactNumber)
			w.writeUint64(math.Float64bits(real(v.z)))
			w.writeUint64(math.Float64bits(imag(v.z)))
		}
	case Character:
		w.writeByte(sbcTagChar)
		w.writeUint32(uint32(v))
	case *String:
		if v == nil {
			return errors.New("unsupported nil *String constant")
		}
		w.writeByte(sbcTagString)
		w.writeString(string(v.chars))
	case Symbol:
		w.writeByte(sbcTagSymbol)
		return w.writeSymbol(v)
	case *Pair:
		if v == nil {
			return errors.New("unsupported nil *Pair constant")
		}
		w.writeByte(sbcTagPair)
		if err := w.writeExpr(v.car, depth+1); err != nil {
			return err
		}
		if err := w.writeExpr(v.cdr, depth+1); err != nil {
			return err
		}
		return w.writeOrigin(v.origin, depth+1)
	case *Vector:
		if v == nil {
			return errors.New("unsupported nil *Vector constant")
		}
		w.writeByte(sbcTagVector)
		w.writeUvarint(uint64(len(v.elements)))
		for _, elem := range v.elements {
			if err := w.writeExpr(elem, depth+1); err != nil {
				return err
			}
		}
	case *vmSyntaxConst:
		if v == nil {
			return errors.New("unsupported nil *vmSyntaxConst constant")
		}
		w.writeByte(sbcTagSyntaxConst)
		if err := w.writeExpr(v.datum, depth+1); err != nil {
			return err
		}
		return w.writeOrigin(v.origin, depth+1)
	default:
		return fmt.Errorf("unsupported constant type %T", e)
	}
	return nil
}

// sbcReader reads little-endian binary values from data with bounds checking.
type sbcReader struct {
	data []byte
	pos  int
}

func (r *sbcReader) remaining() int {
	return len(r.data) - r.pos
}

func (r *sbcReader) readByte() (byte, error) {
	if r.pos >= len(r.data) {
		return 0, errors.New("sbc: unexpected EOF")
	}
	b := r.data[r.pos]
	r.pos++
	return b, nil
}

func (r *sbcReader) readBool() (bool, error) {
	b, err := r.readByte()
	if err != nil {
		return false, err
	}
	switch b {
	case 0:
		return false, nil
	case 1:
		return true, nil
	default:
		return false, fmt.Errorf("sbc: invalid boolean byte %d", b)
	}
}

func (r *sbcReader) readUint16() (uint16, error) {
	if r.remaining() < 2 {
		return 0, errors.New("sbc: unexpected EOF reading uint16")
	}
	v := binary.LittleEndian.Uint16(r.data[r.pos : r.pos+2])
	r.pos += 2
	return v, nil
}

func (r *sbcReader) readUint32() (uint32, error) {
	if r.remaining() < 4 {
		return 0, errors.New("sbc: unexpected EOF reading uint32")
	}
	v := binary.LittleEndian.Uint32(r.data[r.pos : r.pos+4])
	r.pos += 4
	return v, nil
}

func (r *sbcReader) readUint64() (uint64, error) {
	if r.remaining() < 8 {
		return 0, errors.New("sbc: unexpected EOF reading uint64")
	}
	v := binary.LittleEndian.Uint64(r.data[r.pos : r.pos+8])
	r.pos += 8
	return v, nil
}

func (r *sbcReader) readUvarint() (uint64, error) {
	v, n := binary.Uvarint(r.data[r.pos:])
	if n <= 0 {
		if n == 0 {
			return 0, errors.New("sbc: unexpected EOF reading uvarint")
		}
		return 0, errors.New("sbc: uvarint overflow")
	}
	r.pos += n
	return v, nil
}

func (r *sbcReader) readVarint() (int64, error) {
	v, n := binary.Varint(r.data[r.pos:])
	if n <= 0 {
		if n == 0 {
			return 0, errors.New("sbc: unexpected EOF reading varint")
		}
		return 0, errors.New("sbc: varint overflow")
	}
	r.pos += n
	return v, nil
}

// readCount reads a slice length and verifies it cannot exceed remaining input bytes.
func (r *sbcReader) readCount(minItemSize int) (int, error) {
	u, err := r.readUvarint()
	if err != nil {
		return 0, err
	}
	if minItemSize > 0 && u > uint64(r.remaining()/minItemSize) {
		return 0, fmt.Errorf("sbc: length %d exceeds remaining payload (%d bytes)", u, r.remaining())
	}
	return int(u), nil
}

func (r *sbcReader) readBytes() ([]byte, error) {
	n, err := r.readCount(1)
	if err != nil {
		return nil, err
	}
	out := make([]byte, n)
	copy(out, r.data[r.pos:r.pos+n])
	r.pos += n
	return out, nil
}

func (r *sbcReader) readString() (string, error) {
	n, err := r.readCount(1)
	if err != nil {
		return "", err
	}
	s := string(r.data[r.pos : r.pos+n])
	r.pos += n
	return s, nil
}

func (r *sbcReader) readSymbol() (Symbol, error) {
	s, err := r.readString()
	if err != nil {
		return Symbol{}, err
	}
	return Symbol{content: s}, nil
}

func (r *sbcReader) readBigInt() (*big.Int, error) {
	sign, err := r.readByte()
	if err != nil {
		return nil, err
	}
	if sign == 0 {
		return new(big.Int), nil
	}
	if sign != 1 && sign != 2 {
		return nil, fmt.Errorf("sbc: invalid bigint sign tag %d", sign)
	}
	b, err := r.readBytes()
	if err != nil {
		return nil, err
	}
	i := new(big.Int).SetBytes(b)
	if sign == 2 {
		i.Neg(i)
	}
	return i, nil
}

func (r *sbcReader) readOrigin(depth int) (*Origin, error) {
	if depth > sbcMaxDepth {
		return nil, errors.New("sbc: origin nesting exceeds maximum depth")
	}
	present, err := r.readBool()
	if err != nil {
		return nil, err
	}
	if !present {
		return nil, nil
	}
	file, err := r.readString()
	if err != nil {
		return nil, err
	}
	line, err := r.readVarint()
	if err != nil {
		return nil, err
	}
	col, err := r.readVarint()
	if err != nil {
		return nil, err
	}
	offset, err := r.readVarint()
	if err != nil {
		return nil, err
	}
	length, err := r.readVarint()
	if err != nil {
		return nil, err
	}
	numMacros, err := r.readCount(1)
	if err != nil {
		return nil, err
	}
	var macros []string
	if numMacros > 0 {
		macros = make([]string, numMacros)
		for i := range macros {
			m, err := r.readString()
			if err != nil {
				return nil, err
			}
			macros[i] = m
		}
	}
	numChildren, err := r.readCount(1)
	if err != nil {
		return nil, err
	}
	var children []*Origin
	if numChildren > 0 {
		children = make([]*Origin, numChildren)
		for i := range children {
			c, err := r.readOrigin(depth + 1)
			if err != nil {
				return nil, err
			}
			children[i] = c
		}
	}
	return &Origin{
		Span: SourceSpan{
			File:   file,
			Line:   int(line),
			Column: int(col),
			Offset: int(offset),
			Length: int(length),
		},
		Macros:   macros,
		children: children,
	}, nil
}

func (r *sbcReader) readProto(chunk *VMChunk, depth int) (*VMProto, error) {
	if depth > sbcMaxDepth {
		return nil, errors.New("sbc: proto nesting exceeds maximum depth")
	}
	name, err := r.readString()
	if err != nil {
		return nil, err
	}
	arity, err := r.readVarint()
	if err != nil {
		return nil, err
	}
	if arity < 0 {
		return nil, fmt.Errorf("sbc: negative arity %d", arity)
	}
	hasRest, err := r.readBool()
	if err != nil {
		return nil, err
	}
	numLocals, err := r.readVarint()
	if err != nil {
		return nil, err
	}
	if numLocals < 0 {
		return nil, fmt.Errorf("sbc: negative numLocals %d", numLocals)
	}
	maxStack, err := r.readVarint()
	if err != nil {
		return nil, err
	}
	if maxStack < 0 {
		return nil, fmt.Errorf("sbc: negative maxStack %d", maxStack)
	}

	codeLen, err := r.readCount(4)
	if err != nil {
		return nil, fmt.Errorf("sbc: proto %q code length: %w", name, err)
	}
	code := make([]uint32, codeLen)
	for i := range code {
		inst, err := r.readUint32()
		if err != nil {
			return nil, fmt.Errorf("sbc: proto %q code[%d]: %w", name, i, err)
		}
		code[i] = inst
	}

	constsLen, err := r.readCount(1)
	if err != nil {
		return nil, fmt.Errorf("sbc: proto %q consts length: %w", name, err)
	}
	consts := make([]Expr, constsLen)
	for i := range consts {
		c, err := r.readExpr(0)
		if err != nil {
			return nil, fmt.Errorf("sbc: proto %q const[%d]: %w", name, i, err)
		}
		consts[i] = c
	}

	protosLen, err := r.readCount(1)
	if err != nil {
		return nil, fmt.Errorf("sbc: proto %q sub-protos length: %w", name, err)
	}
	protos := make([]*VMProto, protosLen)
	for i := range protos {
		sub, err := r.readProto(chunk, depth+1)
		if err != nil {
			return nil, err
		}
		protos[i] = sub
	}

	upvalLen, err := r.readCount(3)
	if err != nil {
		return nil, fmt.Errorf("sbc: proto %q upvalues length: %w", name, err)
	}
	upvalues := make([]vmUpvalueDesc, upvalLen)
	for i := range upvalues {
		isLocal, err := r.readBool()
		if err != nil {
			return nil, fmt.Errorf("sbc: proto %q upvalue[%d].isLocal: %w", name, i, err)
		}
		idx, err := r.readUint16()
		if err != nil {
			return nil, fmt.Errorf("sbc: proto %q upvalue[%d].index: %w", name, i, err)
		}
		upvalues[i] = vmUpvalueDesc{isLocal: isLocal, index: idx}
	}

	flatLen, err := r.readCount(3)
	if err != nil {
		return nil, fmt.Errorf("sbc: proto %q flatUpvals length: %w", name, err)
	}
	var flatUpvals []vmUpvalueDesc
	if flatLen > 0 {
		flatUpvals = make([]vmUpvalueDesc, flatLen)
		for i := range flatUpvals {
			isLocal, err := r.readBool()
			if err != nil {
				return nil, fmt.Errorf("sbc: proto %q flatUpval[%d].isLocal: %w", name, i, err)
			}
			idx, err := r.readUint16()
			if err != nil {
				return nil, fmt.Errorf("sbc: proto %q flatUpval[%d].index: %w", name, i, err)
			}
			flatUpvals[i] = vmUpvalueDesc{isLocal: isLocal, index: idx}
		}
	}

	localNamesLen, err := r.readCount(1)
	if err != nil {
		return nil, fmt.Errorf("sbc: proto %q localNames length: %w", name, err)
	}
	localNames := make([]string, localNamesLen)
	for i := range localNames {
		ln, err := r.readString()
		if err != nil {
			return nil, fmt.Errorf("sbc: proto %q localNames[%d]: %w", name, i, err)
		}
		localNames[i] = ln
	}

	upvalNamesLen, err := r.readCount(1)
	if err != nil {
		return nil, fmt.Errorf("sbc: proto %q upvalNames length: %w", name, err)
	}
	upvalNames := make([]string, upvalNamesLen)
	for i := range upvalNames {
		un, err := r.readString()
		if err != nil {
			return nil, fmt.Errorf("sbc: proto %q upvalNames[%d]: %w", name, i, err)
		}
		upvalNames[i] = un
	}

	flatNamesLen, err := r.readCount(1)
	if err != nil {
		return nil, fmt.Errorf("sbc: proto %q flatNames length: %w", name, err)
	}
	var flatNames []string
	if flatNamesLen > 0 {
		flatNames = make([]string, flatNamesLen)
		for i := range flatNames {
			fn, err := r.readString()
			if err != nil {
				return nil, fmt.Errorf("sbc: proto %q flatNames[%d]: %w", name, i, err)
			}
			flatNames[i] = fn
		}
	}

	typedOpsLen, err := r.readCount(1)
	if err != nil {
		return nil, fmt.Errorf("sbc: proto %q typedOps length: %w", name, err)
	}
	var typedOps []typedOpKind
	if typedOpsLen > 0 {
		typedOps = make([]typedOpKind, typedOpsLen)
		for i := range typedOps {
			b, err := r.readByte()
			if err != nil {
				return nil, fmt.Errorf("sbc: proto %q typedOps[%d]: %w", name, i, err)
			}
			typedOps[i] = typedOpKind(b)
		}
	}

	p := &VMProto{
		name:       name,
		arity:      int(arity),
		hasRest:    hasRest,
		numLocals:  int(numLocals),
		maxStack:   int(maxStack),
		code:       code,
		consts:     consts,
		protos:     protos,
		upvalues:   upvalues,
		flatUpvals: flatUpvals,
		localNames: localNames,
		upvalNames: upvalNames,
		flatNames:  flatNames,
		typedOps:   typedOps,
		chunk:      chunk,
	}
	if len(p.consts) > 0 {
		p.vmConsts = make([]vmVal, len(p.consts))
		for i, c := range p.consts {
			p.vmConsts[i] = vmValFromExpr(c)
		}
	}
	return p, nil
}

func (r *sbcReader) readExpr(depth int) (Expr, error) {
	if depth > sbcMaxDepth {
		return nil, errors.New("sbc: constant nesting exceeds maximum depth")
	}
	tag, err := r.readByte()
	if err != nil {
		return nil, err
	}
	switch tag {
	case sbcTagNil:
		return Nil{}, nil
	case sbcTagBool:
		b, err := r.readBool()
		if err != nil {
			return nil, err
		}
		return Boolean(b), nil
	case sbcTagExactNumber:
		reNum, err := r.readBigInt()
		if err != nil {
			return nil, err
		}
		reDen, err := r.readBigInt()
		if err != nil {
			return nil, err
		}
		if reDen.Sign() <= 0 {
			return nil, errors.New("sbc: invalid exact real denominator")
		}
		imNum, err := r.readBigInt()
		if err != nil {
			return nil, err
		}
		imDen, err := r.readBigInt()
		if err != nil {
			return nil, err
		}
		if imDen.Sign() <= 0 {
			return nil, errors.New("sbc: invalid exact imag denominator")
		}
		re := new(big.Rat).SetFrac(reNum, reDen)
		im := zeroRat
		if imNum.Sign() != 0 {
			im = new(big.Rat).SetFrac(imNum, imDen)
		}
		return Number{re: re, im: im}, nil
	case sbcTagInexactNumber:
		reBits, err := r.readUint64()
		if err != nil {
			return nil, err
		}
		imBits, err := r.readUint64()
		if err != nil {
			return nil, err
		}
		return Number{z: complex(math.Float64frombits(reBits), math.Float64frombits(imBits))}, nil
	case sbcTagChar:
		u, err := r.readUint32()
		if err != nil {
			return nil, err
		}
		return Character(rune(u)), nil
	case sbcTagString:
		s, err := r.readString()
		if err != nil {
			return nil, err
		}
		return newString(s), nil
	case sbcTagSymbol:
		return r.readSymbol()
	case sbcTagPair:
		car, err := r.readExpr(depth + 1)
		if err != nil {
			return nil, err
		}
		cdr, err := r.readExpr(depth + 1)
		if err != nil {
			return nil, err
		}
		origin, err := r.readOrigin(depth + 1)
		if err != nil {
			return nil, err
		}
		return &Pair{car: car, cdr: cdr, origin: origin}, nil
	case sbcTagVector:
		n, err := r.readCount(1)
		if err != nil {
			return nil, err
		}
		elems := make([]Expr, n)
		for i := range elems {
			e, err := r.readExpr(depth + 1)
			if err != nil {
				return nil, err
			}
			elems[i] = e
		}
		return &Vector{elements: elems}, nil
	case sbcTagSyntaxConst:
		datum, err := r.readExpr(depth + 1)
		if err != nil {
			return nil, err
		}
		origin, err := r.readOrigin(depth + 1)
		if err != nil {
			return nil, err
		}
		return &vmSyntaxConst{datum: datum, origin: origin}, nil
	default:
		return nil, fmt.Errorf("sbc: unknown constant tag %d", tag)
	}
}
