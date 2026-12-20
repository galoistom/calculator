//go:build js && wasm

package main

import (
	"bytes"
	"strings"
	"syscall/js"
)

var active *Machine
var webTypes typeSession
var webMode string
var stdoutBuf bytes.Buffer

func getExpression() string {
	if expr := js.Global().Get("expression"); !expr.IsUndefined() {
		return expr.String()
	}
	return ""
}

func main() {
	output = &stdoutBuf
	var err error
	webMode = js.Global().Get("schemeMode").String()
	environment, err = sessionEnvironment(newPorts(), webMode != "bare")
	if err != nil {
		js.Global().Get("console").Call("error", "InitEnvironment failed: "+err.Error())
		return
	}
	if input := getExpression(); input != "" {
		if _, err := Process(input); err != nil {
			println("error:", err.Error())
		}
	}
	js.Global().Set("calcForm", js.FuncOf(func(_ js.Value, args []js.Value) any {
		code, err := topLevelForm(args[0].String(), args[1].Int())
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
		result, err := webResult(process(args[0].String()))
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
		onReady.Invoke(webNames())
	}
	select {}
}

func webResult(res Expr, err error) (string, error) {
	if err != nil || res == nil {
		return "", err
	}
	return formatValue(res)
}

// stepWeb owns one submission until completion or cancellation. Returning
// between batches lets the worker receive stop messages and drain stdout.
func stepWeb(_ js.Value, args []js.Value) any {
	switch args[0].String() {
	case "start":
		if active != nil {
			return map[string]any{"error": "interpreter busy"}
		}
		stdoutBuf.Reset()
		var step evalStep
		source := args[1].String()
		if webMode == "typed" || webMode == "check" {
			step = typedSourceStep("<repl>", source, environment, &webTypes, webMode == "typed")
		} else {
			step = sourceStep(source, environment)
		}
		if args[2].Bool() && step.err != nil {
			msg := step.err.Error()
			if step.err == errIncompleteInput || strings.Contains(msg, "is not closed") || strings.Contains(msg, "unterminated string literal") || strings.Contains(msg, "expected expression after") {
				return map[string]any{"incomplete": true}
			}
		}
		active = &Machine{current: await("result", step, returned)}
	case "stop":
		if active != nil {
			active.Cancel()
			active = nil
		}
		stdoutBuf.Reset()
		return map[string]any{"stopped": true}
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
		value, err = render(res, writeMode)
	} else {
		value, err = webResult(res, err)
	}
	active = nil
	reply := map[string]any{"value": value, "stdout": stdoutBuf.String(), "names": webNames()}
	if err != nil {
		reply["error"] = err.Error()
	}
	return reply
}

// Inspect keys only. Completing a name must never force a lazy binding.
func webNames() []any {
	env := environment
	if webMode == "check" && webTypes.scope != nil {
		env = webTypes.scope
	}
	seen := map[string]bool{}
	var names []any
	for ; env != nil; env = env.parent {
		for name := range env.bindings {
			if !seen[name] && !strings.ContainsRune(name, 0) {
				names = append(names, name)
				seen[name] = true
			}
		}
	}
	return names
}
