package editorapp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"calculator/internal/scheme"
)

type schemeTimer struct {
	id        int
	timer     *time.Timer
	callback  scheme.Expr
	cancelled bool
}

type schemeTimerManager struct {
	mu     sync.Mutex
	nextID int
	timers map[int]*schemeTimer
	closed bool
}

var (
	schemeTimerManagersMu sync.RWMutex
	schemeTimerManagers   = make(map[*EditorApp]*schemeTimerManager)
)

func getSchemeTimerManager(a *EditorApp) *schemeTimerManager {
	if a == nil {
		return nil
	}
	schemeTimerManagersMu.RLock()
	tm, ok := schemeTimerManagers[a]
	schemeTimerManagersMu.RUnlock()
	if ok {
		return tm
	}
	schemeTimerManagersMu.Lock()
	defer schemeTimerManagersMu.Unlock()
	if tm, ok = schemeTimerManagers[a]; ok {
		return tm
	}
	tm = &schemeTimerManager{
		timers: make(map[int]*schemeTimer),
	}
	schemeTimerManagers[a] = tm
	return tm
}

func (a *EditorApp) closeSchemeTimers() {
	if a == nil {
		return
	}
	schemeTimerManagersMu.Lock()
	tm, ok := schemeTimerManagers[a]
	if ok {
		delete(schemeTimerManagers, a)
	}
	schemeTimerManagersMu.Unlock()
	if !ok || tm == nil {
		return
	}

	tm.mu.Lock()
	tm.closed = true
	for id, entry := range tm.timers {
		entry.cancelled = true
		if entry.timer != nil {
			entry.timer.Stop()
		}
		delete(tm.timers, id)
	}
	tm.mu.Unlock()
}

func (a *EditorApp) runAfterTimer(ms float64, callback scheme.Expr) (int, bool) {
	tm := getSchemeTimerManager(a)
	if tm == nil {
		return 0, false
	}
	if ms < 0 || math.IsNaN(ms) || math.IsInf(ms, 0) {
		ms = 0
	}
	dur := time.Duration(ms * float64(time.Millisecond))

	tm.mu.Lock()
	defer tm.mu.Unlock()
	if tm.closed {
		return 0, false
	}
	tm.nextID++
	id := tm.nextID
	entry := &schemeTimer{
		id:       id,
		callback: callback,
	}
	tm.timers[id] = entry
	entry.timer = time.AfterFunc(dur, func() {
		tm.mu.Lock()
		skip := tm.closed || entry.cancelled
		tm.mu.Unlock()
		if skip {
			return
		}
		a.session.PostEvent(func() {
			tm.mu.Lock()
			run := !tm.closed && !entry.cancelled
			delete(tm.timers, id)
			tm.mu.Unlock()
			if !run {
				return
			}
			if _, err := a.callSchemeExpr(entry.callback, nil); err != nil {
				a.session.SetMessage("Timer callback error: " + err.Error())
			}
		})
	})
	return id, true
}

func (a *EditorApp) cancelTimer(id int) bool {
	tm := getSchemeTimerManager(a)
	if tm == nil {
		return false
	}
	tm.mu.Lock()
	entry, ok := tm.timers[id]
	if !ok || entry.cancelled {
		tm.mu.Unlock()
		return false
	}
	entry.cancelled = true
	if entry.timer != nil {
		entry.timer.Stop()
	}
	delete(tm.timers, id)
	tm.mu.Unlock()
	return true
}

func (a *EditorApp) registerTimerAndJSONPrimitives() {
	env := a.env
	varPrim := func(name string, f func([]scheme.Expr) (scheme.Expr, error)) {
		env.Define(name, scheme.NewAction(name, f))
	}

	scheme.Primitive(env, "editor-run-after", 2, func(args []scheme.Expr) (scheme.Expr, error) {
		ms, err := expectFloat("editor-run-after ms", args[0])
		if err != nil {
			return nil, err
		}
		if err := validateSchemeCallable("editor-run-after callback", args[1]); err != nil {
			return nil, err
		}
		id, ok := a.runAfterTimer(ms, args[1])
		if !ok {
			return scheme.Boolean(false), nil
		}
		return scheme.Integer(id), nil
	})

	scheme.Primitive(env, "editor-cancel-timer!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		id, err := expectInt("editor-cancel-timer! timer-id", args[0])
		if err != nil {
			return nil, err
		}
		return scheme.Truth(a.cancelTimer(id)), nil
	})

	scheme.Primitive(env, "editor-json-encode", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		encoded, err := encodeSchemeJSON(a.env, args[0])
		if err != nil {
			return nil, err
		}
		return scheme.NewString(encoded), nil
	})

	varPrim("editor-json-decode", func(args []scheme.Expr) (scheme.Expr, error) {
		if len(args) < 1 || len(args) > 2 {
			return nil, fmt.Errorf("editor-json-decode expects 1 or 2 arguments")
		}
		raw, err := expectString("editor-json-decode", args[0])
		if err != nil {
			return nil, err
		}
		val, decErr := decodeSchemeJSON(raw)
		if decErr != nil {
			if len(args) == 2 {
				return args[1], nil
			}
			return nil, decErr
		}
		return val, nil
	})
}

func encodeSchemeJSON(env *scheme.Environment, v scheme.Expr) (string, error) {
	var buf bytes.Buffer
	if err := writeSchemeJSON(&buf, env, v); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func writeJSONString(buf *bytes.Buffer, s string) error {
	var tmp bytes.Buffer
	enc := json.NewEncoder(&tmp)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(s); err != nil {
		return err
	}
	b := bytes.TrimSuffix(tmp.Bytes(), []byte{'\n'})
	buf.Write(b)
	return nil
}

func writeSchemeJSON(buf *bytes.Buffer, env *scheme.Environment, v scheme.Expr) error {
	switch x := v.(type) {
	case nil:
		buf.WriteString("null")
		return nil
	case scheme.Boolean:
		if bool(x) {
			buf.WriteString("true")
		} else {
			buf.WriteString("false")
		}
		return nil
	case scheme.Symbol:
		if x.Name() == "null" {
			buf.WriteString("null")
			return nil
		}
		return writeJSONString(buf, x.Name())
	case *scheme.String:
		return writeJSONString(buf, x.Print())
	case scheme.Number:
		return writeSchemeJSONNumber(buf, x)
	case scheme.Nil:
		buf.WriteString("[]")
		return nil
	case *scheme.Vector:
		listExpr, err := scheme.EvalForm(scheme.MakeList(scheme.NewSymbol("vector->list"), scheme.MakeList(scheme.NewSymbol("quote"), x)), env)
		if err != nil {
			return fmt.Errorf("editor-json-encode vector: %w", err)
		}
		elems, err := unwrapProperSchemeList(listExpr)
		if err != nil {
			return fmt.Errorf("editor-json-encode vector: %w", err)
		}
		return writeSchemeJSONArray(buf, env, elems)
	case *scheme.Pair:
		elems, err := unwrapProperSchemeList(x)
		if err != nil {
			return fmt.Errorf("editor-json-encode: %w", err)
		}
		if isJSONObjectAlist(elems) {
			return writeSchemeJSONObject(buf, env, elems)
		}
		return writeSchemeJSONArray(buf, env, elems)
	default:
		return fmt.Errorf("editor-json-encode: unsupported value %s", scheme.Print(v))
	}
}

func writeSchemeJSONNumber(buf *bytes.Buffer, n scheme.Number) error {
	if iv, ok := scheme.AsInt64(n); ok {
		buf.WriteString(strconv.FormatInt(iv, 10))
		return nil
	}
	s, err := scheme.FormatValue(n)
	if err != nil {
		return fmt.Errorf("editor-json-encode number: %w", err)
	}
	if !strings.ContainsAny(s, "./eEiI") {
		if _, ok := new(big.Int).SetString(s, 10); ok {
			buf.WriteString(s)
			return nil
		}
	}
	if strings.ContainsRune(s, 'i') || strings.ContainsRune(s, 'I') {
		return fmt.Errorf("editor-json-encode: complex numbers are not supported in JSON (%s)", s)
	}
	var f float64
	if strings.ContainsRune(s, '/') {
		var rat big.Rat
		if _, ok := rat.SetString(s); !ok {
			return fmt.Errorf("editor-json-encode: invalid rational %q", s)
		}
		f, _ = rat.Float64()
	} else {
		f, err = strconv.ParseFloat(s, 64)
		if err != nil {
			return fmt.Errorf("editor-json-encode: invalid number %q", s)
		}
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return fmt.Errorf("editor-json-encode: non-finite number %q", s)
	}
	buf.WriteString(strconv.FormatFloat(f, 'g', -1, 64))
	return nil
}

func unwrapProperSchemeList(v scheme.Expr) ([]scheme.Expr, error) {
	var elems []scheme.Expr
	cur := v
	for {
		if _, ok := cur.(scheme.Nil); ok {
			return elems, nil
		}
		p, ok := cur.(*scheme.Pair)
		if !ok {
			return nil, fmt.Errorf("expected a proper list")
		}
		elems = append(elems, p.Car())
		cur = p.Cdr()
	}
}

func jsonAlistKey(v scheme.Expr) (string, bool) {
	switch k := v.(type) {
	case scheme.Symbol:
		return k.Name(), true
	case *scheme.String:
		return k.Print(), true
	default:
		return "", false
	}
}

func isJSONObjectAlist(elems []scheme.Expr) bool {
	if len(elems) == 0 {
		return false
	}
	for _, el := range elems {
		p, ok := el.(*scheme.Pair)
		if !ok {
			return false
		}
		if _, ok := jsonAlistKey(p.Car()); !ok {
			return false
		}
	}
	return true
}

func writeSchemeJSONArray(buf *bytes.Buffer, env *scheme.Environment, elems []scheme.Expr) error {
	buf.WriteByte('[')
	for i, el := range elems {
		if i > 0 {
			buf.WriteByte(',')
		}
		if err := writeSchemeJSON(buf, env, el); err != nil {
			return err
		}
	}
	buf.WriteByte(']')
	return nil
}

func writeSchemeJSONObject(buf *bytes.Buffer, env *scheme.Environment, elems []scheme.Expr) error {
	buf.WriteByte('{')
	seen := make(map[string]struct{}, len(elems))
	wrote := 0
	for _, el := range elems {
		p := el.(*scheme.Pair)
		key, _ := jsonAlistKey(p.Car())
		if _, dup := seen[key]; dup {
			// Match Scheme assoc/alist-get shadowing where the first entry wins.
			continue
		}
		seen[key] = struct{}{}
		if wrote > 0 {
			buf.WriteByte(',')
		}
		wrote++
		if err := writeJSONString(buf, key); err != nil {
			return err
		}
		buf.WriteByte(':')
		if err := writeSchemeJSON(buf, env, p.Cdr()); err != nil {
			return err
		}
	}
	buf.WriteByte('}')
	return nil
}

func decodeSchemeJSON(raw string) (scheme.Expr, error) {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, fmt.Errorf("editor-json-decode: %w", err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("editor-json-decode: unexpected trailing data")
	}
	return jsonValueToScheme(v)
}

func jsonValueToScheme(v any) (scheme.Expr, error) {
	switch x := v.(type) {
	case nil:
		return scheme.NewSymbol("null"), nil
	case bool:
		return scheme.Boolean(x), nil
	case string:
		return scheme.NewString(x), nil
	case json.Number:
		s := x.String()
		if !strings.ContainsAny(s, ".eE") {
			if iv, err := strconv.ParseInt(s, 10, 64); err == nil {
				if iv == int64(int(iv)) {
					return scheme.Integer(int(iv)), nil
				}
			}
			forms, err := scheme.ParseAll("", s)
			if err == nil && len(forms) == 1 {
				return forms[0], nil
			}
		}
		f, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return nil, fmt.Errorf("editor-json-decode number %q: %w", s, err)
		}
		return floatToScheme(f), nil
	case []any:
		items := make([]scheme.Expr, len(x))
		for i, el := range x {
			conv, err := jsonValueToScheme(el)
			if err != nil {
				return nil, err
			}
			items[i] = conv
		}
		return scheme.MakeList(items...), nil
	case map[string]any:
		if len(x) == 0 {
			return scheme.Nil{}, nil
		}
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		pairs := make([]scheme.Expr, len(keys))
		for i, k := range keys {
			conv, err := jsonValueToScheme(x[k])
			if err != nil {
				return nil, err
			}
			pairs[i] = scheme.Cons(scheme.NewSymbol(k), conv)
		}
		return scheme.MakeList(pairs...), nil
	default:
		return nil, fmt.Errorf("editor-json-decode: unexpected type %T", v)
	}
}
