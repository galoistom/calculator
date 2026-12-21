import {minimalSetup} from "codemirror"
import {setDiagnostics} from "@codemirror/lint"
import {EditorView, hoverTooltip, keymap, lineNumbers, highlightActiveLine, highlightActiveLineGutter} from "@codemirror/view"
import {indentMore, indentLess, insertNewlineAndIndent, toggleComment} from "@codemirror/commands"
import {HighlightStyle, syntaxHighlighting, syntaxTree, bracketMatching, StreamLanguage} from "@codemirror/language"
import {closeCompletion, autocompletion, acceptCompletion, completionStatus, startCompletion, moveCompletionSelection, closeBrackets, closeBracketsKeymap} from "@codemirror/autocomplete"
import {scheme} from "@codemirror/legacy-modes/mode/scheme"
import {tags} from "@lezer/highlight"
import {searchKeymap, highlightSelectionMatches} from "@codemirror/search"

const colors = HighlightStyle.define([
  {tag: [tags.keyword, tags.standard(tags.variableName)], color: "var(--pink)"},
  {tag: [tags.special(tags.variableName), tags.labelName, tags.definition(tags.variableName)], color: "var(--cyan)"},
  {tag: [tags.number, tags.bool, tags.atom], color: "var(--purple)"},
  {tag: [tags.string, tags.character], color: "var(--yellow)"},
  {tag: [tags.bracket, tags.paren, tags.squareBracket], color: "var(--bracket)"},
  {tag: tags.comment, color: "var(--comment)", fontStyle: "italic"},
])

export function createEditor(parent, actions) {
  const source = !!actions.onChange
  const history = []
  let options = []
  let details = new Map()
  function setNames(names, mode, signatures = new Map()) {
    details = signatures
    const keywords = "define lambda if begin quote set! define-syntax syntax-rules defmacro delay".split(" ")
    if (mode === "typed" || mode === "check") keywords.push("ann", ":", "Integer", "Number", "String", "Boolean")
    options = [...new Set([...keywords, ...names, ...signatures.keys()])].sort().map(label => ({label, detail: details.get(label)}))
  }
  function signatureAt(state, pos, includeCall) {
    if (/string|comment/i.test(syntaxTree(state).resolveInner(pos, -1).name)) return ""
    const line = state.doc.lineAt(pos)
    const left = state.sliceDoc(Math.max(line.from, pos - 512), pos)
    const token = /[^\s()[\]";',`]*$/.exec(left)[0] +
      /^[^\s()[\]";',`]*/.exec(line.text.slice(pos - line.from))[0]
    const call = includeCall && /\(\s*([^\s()[\]]+)[^()]*$/.exec(state.sliceDoc(Math.max(0, pos - 512), pos))?.[1]
    const name = details.has(token) ? token : call
    if (!details.has(name)) return ""
    const detail = details.get(name)
    return detail.startsWith("(" + name + " ") ? detail : name + "  " + detail
  }
  function showSignature(view) {
    const {state} = view
    actions.hint(signatureAt(state, state.selection.main.head, true))
  }
  function diagnose(message) {
    const {doc} = view.state
    const match = /<editor>:(\d+):(\d+)/.exec(message)
    const marks = []
    if (match) {
      const line = doc.line(Math.min(doc.lines, Math.max(1, Number(match[1]))))
      const from = line.from + [...line.text].slice(0, Number(match[2])-1).join("").length
      marks.push({from, to: line.to, severity: "error", message})
    }
    view.dispatch(setDiagnostics(view.state, marks))
    return marks[0]?.from
  }
  function complete(context) {
    const node = syntaxTree(context.state).resolveInner(context.pos, -1)
    if (/string|comment/i.test(node.name)) return null
    const word = context.matchBefore(/[^\s()[\]";',`]+/)
    if (!word && !context.explicit) return null
    return {from: word?.from ?? context.pos, options}
  }
  let cursor = 0, draft = ""
  const text = () => view.state.doc.toString()
  function replace(code, index = history.length) {
    cursor = index
    view.dispatch({changes: {from: 0, to: view.state.doc.length, insert: code},
      selection: {anchor: source ? 0 : code.length}, scrollIntoView: true})
    view.focus()
  }
  function recall(dir) {
    const {doc, selection: {main}} = view.state
    if (source || !main.empty || doc.lineAt(main.head).number !== (dir < 0 ? 1 : doc.lines)) return false
    const next = cursor + dir
    if (next < 0 || next > history.length) return false
    if (cursor === history.length) draft = text()
    replace(history[next] ?? draft, next)
    return true
  }
  function remember(code, keep) {
    if (code !== history.at(-1)) history.push(code)
    if (history.length > 200) history.shift()
    if (keep) cursor = history.length
    else replace("")
  }
  const view = new EditorView({
    parent, doc: actions.doc ?? "",
    extensions: [
      EditorView.contentAttributes.of({"aria-label": source ? "Scheme source" : "Scheme input"}),
      syntaxHighlighting(colors),
      hoverTooltip((view, pos) => {
        const text = signatureAt(view.state, pos, false)
        if (!text) return null
        return {pos, above: true, create() {
          const dom = document.createElement("code")
          dom.className = "signature"
          dom.textContent = text
          return {dom}
        }}
      }),
      EditorView.updateListener.of(update => {
        if (update.view.hasFocus && (update.focusChanged || update.selectionSet || update.docChanged)) showSignature(update.view)
      }),
      source ? [
        lineNumbers(), highlightActiveLine(), highlightActiveLineGutter(),
        highlightSelectionMatches(), keymap.of(searchKeymap),
        EditorView.updateListener.of(update => {
          if (update.docChanged || update.selectionSet) actions.onChange(update)
        }),
      ] : [],
      EditorView.lineWrapping,
      StreamLanguage.define(scheme), bracketMatching(), closeBrackets(),
      autocompletion({override: [complete], defaultKeymap: false, activateOnTyping: false}),
      keymap.of([
        {key: "Ctrl-Space", run: startCompletion},
        {key: "Escape", run: closeCompletion},
        {key: "Tab", run: v => {
          if (completionStatus(v.state)) { acceptCompletion(v); return true }
          const {head, empty} = v.state.selection.main
          const prefix = v.state.sliceDoc(v.state.doc.lineAt(head).from, head)
          return empty && /[^\s()[\]]$/.test(prefix) ? startCompletion(v) : indentMore(v)
        }},
        {key: "Shift-Tab", run: indentLess},
        {key: "Mod-/", run: toggleComment},
        {key: "ArrowUp", run: moveCompletionSelection(false)},
        {key: "ArrowDown", run: moveCompletionSelection(true)},
        {key: "Enter", run: () => {
          if (view.composing) return false
          if (completionStatus(view.state)) { acceptCompletion(view); return true }
          if (source) return insertNewlineAndIndent(view)
          if (view.state.selection.main.head < view.state.doc.length) return insertNewlineAndIndent(view)
          return actions.submit(true)
        }},
        {key: "Shift-Enter", run: insertNewlineAndIndent},
        {key: "Mod-Enter", run: () => actions.submit(false)},
        {key: "ArrowUp", run: () => recall(-1)},
        {key: "ArrowDown", run: () => recall(1)},
        {key: "Ctrl-l", run: actions.clear},
        {key: "Ctrl-r", run: actions.search},
        {key: "Ctrl-c", run: () => view.state.selection.main.empty && actions.stop()},
        ...closeBracketsKeymap,
      ]),
      minimalSetup,
    ],
  })
  return {setNames, history, text, replace, remember, diagnose, focus: () => view.focus(),
    jump(pos) {
      view.dispatch({selection: {anchor: pos}, scrollIntoView: true})
      view.focus()
    },
    updateHint() { if (view.hasFocus) showSignature(view) },
    selection: () => view.state.selection.main,
    continueLine: () => insertNewlineAndIndent(view)}
}
