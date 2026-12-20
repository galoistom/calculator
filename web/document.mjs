import {createEditor} from "./editor.mjs"
import {read, write} from "./layout.mjs"

const $ = selector => document.querySelector(selector)
const starter = `;; Run this file, then try (square 12) in the REPL.
(define (square x)
  (* x x))

(map square '(1 2 3 4 5))
`

export function createDocument(actions) {
  const draft = read("draft", {name: "main.scm", code: starter})
  const filename = $("#filename")
  filename.textContent = draft.name
  const editor = createEditor($("#program"), {...actions, doc: draft.code, onChange})
  function onChange({state, docChanged}) {
    const head = state.selection.main.head
    const line = state.doc.lineAt(head)
    $("#position").textContent = "Ln " + line.number + ", Col " + (head - line.from + 1)
    if (docChanged) persist()
    actions.changed(docChanged)
  }
  function persist() {
    const ok = write("draft", {name: filename.textContent, code: editor.text()})
    $("#saved").textContent = ok ? "Saved locally" : "Autosave unavailable"
  }
  $("#position").textContent = "Ln 1, Col 1"
  const file = $("#file")
  $("#open").onclick = () => file.click()
  file.onchange = async () => {
    const [selected] = file.files
    if (!selected) return
    file.value = ""
    try {
      const code = (await selected.text()).replace(/\r\n?/g, "\n")
      if (editor.text() && !confirm("Replace the editor contents and local draft? The running session will stay unchanged.")) return
      filename.textContent = selected.name
      editor.replace(code)
      persist()
    } catch {
      $("#saved").textContent = "Could not open file"
    }
  }
  $("#save").onclick = () => {
    const link = document.createElement("a")
    link.download = filename.textContent.replace(/(\.scm)?$/i, ".scm")
    link.href = URL.createObjectURL(new Blob([editor.text()], {type: "text/plain;charset=utf-8"}))
    link.click()
    setTimeout(() => URL.revokeObjectURL(link.href), 1000)
  }
  return editor
}
