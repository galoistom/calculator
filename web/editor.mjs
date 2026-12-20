import {minimalSetup} from "codemirror"
import {EditorView, keymap, lineNumbers, highlightActiveLine, highlightActiveLineGutter} from "@codemirror/view"
import {indentMore, indentLess, insertNewlineAndIndent, toggleComment} from "@codemirror/commands"
import {HighlightStyle, syntaxHighlighting, syntaxTree, bracketMatching, StreamLanguage} from "@codemirror/language"
import {closeCompletion, autocompletion, acceptCompletion, completionStatus, startCompletion, moveCompletionSelection, closeBrackets, closeBracketsKeymap} from "@codemirror/autocomplete"
import {scheme} from "@codemirror/legacy-modes/mode/scheme"
import {tags} from "@lezer/highlight"
import {searchKeymap, highlightSelectionMatches} from "@codemirror/search"

const colors = HighlightStyle.define([
  {tag: [tags.keyword, tags.standard(tags.variableName), tags.special(tags.variableName)], color: "var(--keyword)"},
  {tag: [tags.number, tags.bool, tags.atom], color: "var(--number)"},
  {tag: [tags.string, tags.character], color: "var(--accent)"},
  {tag: tags.comment, color: "var(--muted)", fontStyle: "italic"},
])

export function createEditor(parent, actions) {
  const source = !!actions.onChange
  const history = []
  let options = []
  function setNames(names, mode) {
    const keywords = "define lambda if begin quote set! define-syntax syntax-rules defmacro delay".split(" ")
    if (mode === "typed" || mode === "check") keywords.push("ann", ":", "Integer", "Number", "String", "Boolean")
    options = [...new Set([...keywords, ...names])].sort().map(label => ({label}))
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
  return {setNames, history, text, replace, remember, focus: () => view.focus(),
    selection: () => view.state.selection.main,
    continueLine: () => insertNewlineAndIndent(view)}
}
