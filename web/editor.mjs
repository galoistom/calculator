import {minimalSetup} from "codemirror"
import {EditorView, keymap} from "@codemirror/view"
import {insertNewlineAndIndent} from "@codemirror/commands"
import {bracketMatching, StreamLanguage} from "@codemirror/language"
import {closeBrackets, closeBracketsKeymap} from "@codemirror/autocomplete"
import {scheme} from "@codemirror/legacy-modes/mode/scheme"

export function createEditor(parent, actions) {
  const history = []
  let cursor = 0, draft = ""
  const text = () => view.state.doc.toString()
  function replace(code, index = history.length) {
    cursor = index
    view.dispatch({changes: {from: 0, to: view.state.doc.length, insert: code},
      selection: {anchor: code.length}, scrollIntoView: true})
    view.focus()
  }
  function recall(dir) {
    const {doc, selection: {main}} = view.state
    if (!main.empty || doc.lineAt(main.head).number !== (dir < 0 ? 1 : doc.lines)) return false
    const next = cursor + dir
    if (next < 0 || next > history.length) return false
    if (cursor === history.length) draft = text()
    replace(history[next] ?? draft, next)
    return true
  }
  function remember(code) {
    if (code !== history.at(-1)) history.push(code)
    if (history.length > 200) history.shift()
    replace("")
  }
  const view = new EditorView({
    parent,
    extensions: [
      EditorView.contentAttributes.of({"aria-label": "Scheme input"}),
      EditorView.lineWrapping,
      StreamLanguage.define(scheme), bracketMatching(), closeBrackets(),
      keymap.of([
        {key: "Enter", run: () => {
          if (view.composing) return false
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
  return {history, text, replace, remember, focus: () => view.focus(),
    continueLine: () => insertNewlineAndIndent(view)}
}
