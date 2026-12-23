//go:build js && wasm

package main

import (
	"bytes"
	"io"
	"strings"
	"syscall/js"

	"calculator/internal/scheme"
)

var active *scheme.Machine
var webTypes scheme.TypeSession
var webMode string
var stdoutBuf bytes.Buffer
var webPrinter *scheme.Environment

func getExpression() string {
	if expr := js.Global().Get("expression"); !expr.IsUndefined() {
		return expr.String()
	}
	return ""
}

func main() {
	analysis := js.Global().Get("analysisOnly").Truthy()
	scheme.SetOutput(&stdoutBuf)
	if analysis {
		scheme.SetOutput(io.Discard)
	}
	webMode = js.Global().Get("schemeMode").String()
	env, err := scheme.SessionEnvironment(webMode != "bare")
	if err != nil {
		js.Global().Get("console").Call("error", "InitEnvironment failed: "+err.Error())
		return
	}
	scheme.SetEnvironment(env)
	if analysis {
		// Analysis workers never run submissions or share a live session.
		js.Global().Set("calcInspect", js.FuncOf(func(_ js.Value, args []js.Value) any {
			text, sig, err := scheme.InspectSource(env, args[0].String(), args[1].String())
			if err != nil {
				return map[string]any{"error": err.Error()}
			}
			signatures := make([]any, 0, len(sig))
			for name, value := range sig {
				signatures = append(signatures, []any{name, value})
			}
			return map[string]any{"text": text, "signatures": signatures, "tree": scheme.InspectionTree(text)}
		}))
		js.Global().Call("onWasmReady")
		select {}
	}
	if input := getExpression(); input != "" {
		if _, err := scheme.Process(input); err != nil {
			println("error:", err.Error())
		}
	}
	js.Global().Set("calcForm", js.FuncOf(func(_ js.Value, args []js.Value) any {
		code, err := scheme.TopLevelForm(args[0].String(), args[1].Int())
		if err != nil {
			return map[string]any{"error": err.Error()}
		}
		return map[string]any{"code": code}
	}))
	js.Global().Set("calcStep", js.FuncOf(stepWeb))
	js.Global().Set("calcEval", js.FuncOf(func(this js.Value, args []js.Value) any {
		if len(args) < 1 || active != nil {
			return "error: expected a code string and idle interpreter"
		}
		stdoutBuf.Reset()
		result, err := webResult(scheme.ProcessSilent(args[0].String()))
		printed := strings.TrimRight(stdoutBuf.String(), "\n")
		stdoutBuf.Reset()
		if err != nil {
			if printed != "" {
				return printed + "\nerror: " + err.Error()
			}
			return "error: " + err.Error()
		}
		switch {
		case printed != "" && result != "":
			return printed + "\n" + result
		case printed != "":
			return printed
		default:
			return result
		}
	}))
	onReady := js.Global().Get("onWasmReady")
	if onReady.Truthy() {
		onReady.Invoke(webBindings(true))
	}
	select {}
}

func webResult(res scheme.Expr, err error) (string, error) {
	if err != nil || res == nil {
		return "", err
	}
	return scheme.FormatValue(res)
}

// stepWeb owns one submission until completion or cancellation. Returning
// between batches lets the worker receive stop messages and drain stdout.
func stepWeb(_ js.Value, args []js.Value) any {
	env := scheme.GetEnvironment()
	switch args[0].String() {
	case "start":
		if active != nil {
			return map[string]any{"error": "interpreter busy"}
		}
		stdoutBuf.Reset()
		var step scheme.EvalStep
		source := args[1].String()
		if webMode == "typed" || webMode == "check" {
			step = scheme.TypedSourceStep("<repl>", source, env, &webTypes, webMode == "typed")
		} else {
			step = scheme.SourceStep(source, env)
		}
		if args[2].Bool() && step.Err() != nil {
			msg := step.Err().Error()
			if scheme.IsIncompleteInputError(step.Err()) || strings.Contains(msg, "is not closed") || strings.Contains(msg, "unterminated string literal") || strings.Contains(msg, "expected expression after") {
				return map[string]any{"incomplete": true}
			}
		}
		active = scheme.NewResultMachine(step)
	case "stop":
		if active != nil {
			active.Cancel()
			active = nil
		}
		stdoutBuf.Reset()
		return map[string]any{"stopped": true, "bindings": webBindings(false)}
	}
	if active == nil {
		return map[string]any{"error": "no active submission"}
	}
	defer stdoutBuf.Reset()
	if !active.RunSteps(16384) {
		return map[string]any{"pending": true, "stdout": stdoutBuf.String()}
	}
	res, err := active.Run()
	var value string
	if webMode == "check" && err == nil && res != nil {
		value, err = scheme.Render(res, true)
	} else {
		value, err = webResult(res, err)
	}
	active = nil
	reply := map[string]any{"value": value, "stdout": stdoutBuf.String(), "bindings": webBindings(false)}
	if err != nil {
		reply["error"] = err.Error()
	}
	return reply
}

// Send the library catalog once, then just the user scope on each change.
func webBindings(library bool) []any {
	env := scheme.GetEnvironment()
	scope := env
	var signatures map[string]string
	if library {
		signatures = scheme.BindingTypes(env, nil)
		scope = env.Parent()
	} else if webTypes.HasScope() {
		// A program can overwrite library procedures. Keep the type printer
		// isolated from such mutations when displaying saved signatures.
		if webPrinter == nil {
			webPrinter, _ = scheme.InitEnvironment()
		}
		if webPrinter != nil {
			signatures = scheme.BindingTypes(webPrinter, &webTypes)
		}
		if webMode == "check" {
			scope = webTypes.Scope()
		}
	}
	seen := map[string]bool{}
	var rows []any
	for ; scope != nil && (library || scope != env.Parent()); scope = scope.Parent() {
		for name, value := range scope.Bindings() {
			if seen[name] || strings.ContainsRune(name, 0) {
				continue
			}
			seen[name] = true
			kind, text := scheme.DescribeBinding(name, value)
			if scheme.IsTypeBinding(value) {
				kind, text = "Checked", ""
			}
			rows = append(rows, map[string]any{"name": name, "kind": kind, "value": text, "signature": signatures[name]})
		}
	}
	return rows
}
