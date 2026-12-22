import {runtime} from "./runtime.mjs"
import {createInspector} from "./inspector.mjs"
import {createDocument} from "./document.mjs"
import {revealRepl} from "./layout.mjs"
import {createEditor} from "./editor.mjs"

const $ = selector => document.querySelector(selector)
const log = $("#log"), run = $("#run"), dialog = $("dialog")
const mode = $("#mode")
let session = mode.value
const examples = {
  "Arithmetic": "(+ 2 (* 3 4))",
  "Lists": "(map (lambda (x) (* x x)) '(1 2 3 4 5))",
  "Recursion": "(define (fib n)\n  (if (< n 2) n\n      (+ (fib (- n 1)) (fib (- n 2)))))\n(fib 10)",
  "Output": '(begin (display "hello") (newline) (+ 40 2))',
}
let worker, current, ready = false
const actions = {
  clear, stop, search,
  hint(text) { $("#signature").textContent = text },
  changed(docChanged) { inspector.changed(docChanged) },
}
const editor = createEditor($("#editor"), {...actions, submit: smart => submit(editor.text(), {smart})})
const program = createDocument({...actions, submit: () => evaluate(false)})
const inspector = createInspector(program, editor)
function element(tag, text, className = "") {
  const node = document.createElement(tag)
  node.className = className
  node.textContent = text
  return node
}
function choice(label, code) {
  const button = element("button", label)
  button.onclick = () => {
    if (dialog.open) dialog.close()
    revealRepl()
    editor.replace(code)
  }
  return button
}
for (const [label, code] of Object.entries(examples)) $("#examples").append(choice(label, code))

function search(samples = false) {
  $("#title").textContent = samples ? "Examples" : "History"
  const codes = samples ? Object.values(examples) : editor.history.slice().reverse()
  const field = $("dialog input")
  field.value = ""
  field.oninput = () => {
    const matches = codes.filter(code => code.includes(field.value))
    $("#matches").replaceChildren(...matches.map(code => choice(code, code)))
    if (!matches.length) $("#matches").textContent = "No expressions found."
  }
  field.oninput()
  dialog.showModal()
  return true
}
function clear() {
  if (current) return false
  log.querySelectorAll("article").forEach(item => item.remove())
  $("#empty").hidden = false
  return true
}
function status(message) {
  $("#status").textContent = message
  run.disabled = !ready
  run.textContent = current ? "Stop" : session === "check" ? "Check file" : "Run file"
  run.classList.toggle("stop", !!current)
  run.title = current ? "Interrupt evaluation" : "Run file in a fresh session (F5)"
  $("#clear").disabled = !!current
  $("#send").disabled = $("#eval").disabled = !ready || !!current
}
function submit(code, {smart = false, source = false, cursor, file} = {}) {
  if (!ready || current || !code.trim()) return true
  revealRepl()
  inspector.transcript()
  current = {code, source, file, node: element("article", ""), output: element("pre", "")}
  status("Running…")
  worker.postMessage({code, smart, cursor})
  return true
}
function evaluate(all) {
  const {from, to, empty} = program.selection()
  const code = program.text()
  if (all) return submit(code, {source: true})
  if (!empty) return submit(code.slice(from, to), {source: true})
  return submit(code, {source: true, cursor: from})
}
function runFile() {
  if (!ready || current) return
  revealRepl()
  boot({code: program.text(), file: $("#filename").textContent})
}
function stop() {
  if (!current) return false
  worker.postMessage({stop: true})
  status("Stopping…")
  run.disabled = true
  return true
}
function receive(reply) {
  if (reply.bindings) inspector.bindings(reply.bindings)
  if (reply.ready) {
    inspector.bindings([], reply.library)
    ready = true
    return status("Ready")
  }
  if (reply.fatal) {
    ready = false
    worker.terminate()
    if (!current) return status(reply.fatal + " · Reset to retry")
    reply.error = reply.fatal
  }
  if (!current) return
  if (reply.form) {
    current.code = reply.form
    return
  }
  if (reply.formError) {
    current = null
    return status(reply.formError)
  }
  const {code, node, output, source, file} = current
  if (reply.incomplete) {
    if (editor.text() === code) editor.continueLine()
  } else {
    if (!node.isConnected) {
      $("#empty").hidden = true
      if (file) {
        const details = element("details", "")
        details.append(element("summary", file), element("pre", code, "source"))
        node.append(details, output)
      } else {
        node.append(element("pre", code, "source"), output)
      }
      log.append(node)
      if (!source) editor.remember(code, editor.text() !== code)
    }
    if (reply.stdout) output.append(reply.stdout)
    if (reply.value) node.append(element("pre", reply.value, "value"))
    if (reply.error) node.append(element("pre", reply.error, "error"))
    if (reply.stopped) node.append(element("pre", "Interrupted"))
    if (!reply.pending) {
      const tools = element("div", reply.elapsed == null ? "" : reply.elapsed.toFixed(1) + " ms", "tools")
      const copy = element("button", "Copy")
      copy.onclick = async () => {
        try {
          await navigator.clipboard.writeText(code)
          copy.textContent = "Copied"
        } catch { copy.textContent = "Copy unavailable" }
      }
      tools.append(copy, choice("Edit", code))
      node.append(tools)
    }
    log.scrollTop = log.scrollHeight
    if (reply.pending) return
  }
  current = null
  status(ready ? "Ready" : "Reset to retry")
}
function boot(pending) {
  worker?.terminate()
  current = null
  ready = false
  clear()
  status("Loading…")
  inspector.reset(session)
  const next = runtime(session)
  worker = next
  next.onmessage = ({data}) => {
    if (worker !== next) return
    receive(data)
    if (data.ready && pending) {
      submit(pending.code, {source: true, file: pending.file})
      pending = null
    }
  }
  next.onerror = event => {
    if (worker !== next) return
    console.error("Worker error:", event)
    receive({fatal: event.message || "Worker failed to load"})
  }
}
run.onclick = () => current ? stop() : runFile()
$("#eval").onclick = () => evaluate(false)
$("#send").onclick = () => submit(editor.text())
$("#clear").onclick = () => { clear(); editor.focus() }
$("#history").onclick = () => search()
$("#samples").onclick = () => search(true)
mode.onchange = () => {
  if (!confirm("Start a new session? This discards definitions and output, keeping both editors and history.")) {
    mode.value = session
    return
  }
  session = mode.value
  boot()
}
$("#reset").onclick = () => {
  if (confirm("Stop execution and discard all definitions? Input history will remain.")) boot()
}
document.addEventListener("keydown", event => {
  if (event.isComposing || dialog.open) return
  const mod = event.ctrlKey || event.metaKey
  if (event.key === "F5") runFile()
  else if (mod && event.key.toLowerCase() === "s") $("#save").click()
  else if (mod && event.shiftKey && event.key === "Enter") evaluate(true)
  else return
  event.preventDefault()
  event.stopPropagation()
}, true)
boot()
program.focus()
