package scheme

import (
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// BindingInfo describes a bound symbol in a Scheme Environment for help/introspection.
type BindingInfo struct {
	Name        string
	Kind        string
	Callable    bool
	Arity       int
	HasRest     bool
	Params      []string
	SourceFile  string
	SourceLine  int
	InferredSig string
}

func normalizeSourcePath(file string) string {
	if file == "" {
		return ""
	}
	slashed := filepath.ToSlash(file)
	for _, marker := range []string{"/internal/", "/stdlib/", "/editor/", "/cmd/", "/gui/"} {
		if idx := strings.Index(slashed, marker); idx >= 0 {
			return slashed[idx+1:]
		}
	}
	return slashed
}

func captureCallerOrigin(skip int) (string, int) {
	_, file, line, ok := runtime.Caller(skip)
	if !ok {
		return "", 0
	}
	return normalizeSourcePath(file), line
}

var specialFormNames = []string{
	"begin", "cond", "define", "define-syntax", "delay", "if",
	"lambda", "let", "let*", "letrec", "or", "and", "quote",
	"quasiquote", "set!", "syntax-case", "syntax-rules",
}

func isCallableExpr(v Expr) bool {
	switch v.(type) {
	case *VMClosure, *Procedure, Procedure, Action, contextualAction, *Continuation:
		return true
	default:
		return false
	}
}

// ListCallableNames returns a sorted slice of all callable symbol names bound in env.
func ListCallableNames(env *Environment) []string {
	if env == nil {
		return nil
	}
	seen := make(map[string]struct{})
	var out []string
	for _, name := range env.BoundNames() {
		v, err := env.Lookup(name)
		if err != nil {
			continue
		}
		if isCallableExpr(v) {
			seen[name] = struct{}{}
			out = append(out, name)
		}
	}
	for _, sf := range specialFormNames {
		if _, ok := seen[sf]; !ok {
			seen[sf] = struct{}{}
			out = append(out, sf)
		}
	}
	slices.Sort(out)
	return out
}

func formatBCTypeName(t bcType) string {
	switch t {
	case bcTypeInt:
		return "Integer"
	case bcTypeFloat:
		return "Float"
	case bcTypeBool:
		return "Boolean"
	case bcTypeString:
		return "String"
	case bcTypePair:
		return "Pair"
	case bcTypeNil:
		return "Null"
	default:
		return "Any"
	}
}

func inferVMProtoSignature(p *VMProto) string {
	if p == nil || p.chunk == nil {
		return ""
	}
	analysis := analyzeProto(p, p.consts, p.chunk.globals, p.chunk.fastOps)
	hasSpecific := false
	params := make([]string, 0, p.arity+1)
	for i := 0; i < p.arity; i++ {
		pt := bcTypeUnknown
		if i < len(analysis.localTypes) {
			pt = analysis.localTypes[i]
		}
		if pt != bcTypeUnknown {
			hasSpecific = true
		}
		params = append(params, formatBCTypeName(pt))
	}
	if p.hasRest {
		params = append(params, "Any...")
	}
	if !hasSpecific {
		return ""
	}
	if len(params) == 0 {
		return "(-> Any)"
	}
	return fmt.Sprintf("(-> %s Any)", strings.Join(params, " "))
}

func extractVMClosureParams(p *VMProto) []string {
	if p == nil {
		return nil
	}
	count := p.arity
	if p.hasRest {
		count++
	}
	params := make([]string, 0, count)
	for i := 0; i < p.arity; i++ {
		if i < len(p.localNames) && p.localNames[i] != "" {
			params = append(params, p.localNames[i])
		} else {
			params = append(params, fmt.Sprintf("arg%d", i+1))
		}
	}
	if p.hasRest {
		if p.arity < len(p.localNames) && p.localNames[p.arity] != "" {
			params = append(params, p.localNames[p.arity])
		} else {
			params = append(params, "rest")
		}
	}
	return params
}

// InspectBinding returns structured introspection metadata for name in env.
func InspectBinding(env *Environment, name string) BindingInfo {
	info := BindingInfo{Name: name, Arity: -1}
	if env == nil {
		info.Kind = "unbound"
		return info
	}
	v, err := env.Lookup(name)
	if err != nil {
		if slices.Contains(specialFormNames, name) {
			info.Kind = "special form"
			info.Callable = true
			return info
		}
		info.Kind = "unbound"
		return info
	}
	switch fn := v.(type) {
	case *VMClosure:
		info.Kind = "Scheme procedure"
		info.Callable = true
		if fn.proto != nil {
			info.Arity = fn.proto.arity
			info.HasRest = fn.proto.hasRest
			info.Params = extractVMClosureParams(fn.proto)
			info.InferredSig = inferVMProtoSignature(fn.proto)
		}
	case *Procedure:
		info.Kind = "Scheme procedure"
		info.Callable = true
		for _, p := range fn.parameters {
			info.Params = append(info.Params, p.Print())
		}
		info.Arity = len(info.Params)
	case Procedure:
		info.Kind = "Scheme procedure"
		info.Callable = true
		for _, p := range fn.parameters {
			info.Params = append(info.Params, p.Print())
		}
		info.Arity = len(info.Params)
	case Action:
		info.Kind = "built-in primitive"
		info.Callable = true
		info.Arity = fn.arity
		info.SourceFile = fn.file
		info.SourceLine = fn.line
		if fn.arity > 0 {
			for i := 0; i < fn.arity; i++ {
				info.Params = append(info.Params, fmt.Sprintf("arg%d", i+1))
			}
		} else if fn.arity < 0 {
			info.HasRest = true
		}
	case contextualAction:
		info.Kind = "built-in primitive"
		info.Callable = true
		info.Arity = -1
		info.HasRest = true
	case *Continuation:
		info.Kind = "continuation"
		info.Callable = true
		info.Arity = 1
		info.Params = []string{"value"}
	default:
		info.Kind = "variable"
	}
	return info
}
