import {createEditor} from "./editor.mjs"

const $ = selector => document.querySelector(selector)
const log = $("#log"), run = $("#run"), dialog = $("dialog")
const mode = $("#mode")
let session = mode.value
const expanded = () => $("main").classList.contains("expanded")
$("#expand").onclick = () => {
  $("main").classList.toggle("expanded")
  $("#expand").setAttribute("aria-pressed", expanded())
  $("#expand").textContent = expanded() ? "Collapse editor" : "Expand editor"
  $("footer span").textContent = expanded() ? "Ctrl / ⌘ ↵ Submit" : "Enter Run or continue"
  editor.focus()
}
const examples = {
  "Arithmetic": "(+ 2 (* 3 4))",
  "Lists": "(map (lambda (x) (* x x)) '(1 2 3 4 5))",
  "Recursion": "(define (fib n)\n  (if (< n 2) n\n      (+ (fib (- n 1)) (fib (- n 2)))))\n(fib 10)",
  "Output": '(begin (display "hello") (newline) (+ 40 2))',
}
let worker, current, ready = false
const editor = createEditor($("#editor"), {submit, clear, stop, search, expanded})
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
    editor.replace(code)
  }
  return button
}
for (const [label, code] of Object.entries(examples)) $("#examples").append(choice(label, code))

function search(samples = false) {
  $("#title").textContent = samples ? "Examples" : "History"
  const codes = samples ? Object.values(examples) : editor.history.slice().reverse()
  const field = $("input")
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
  editor.focus()
  return true
}
function status(message) {
  $("#status").textContent = message
  run.disabled = !ready
  run.textContent = current ? "Stop" : session === "check" ? "Check" : "Run ↵"
  run.classList.toggle("stop", !!current)
  $("#clear").disabled = !!current
}
function submit(smart) {
  const code = editor.text()
  if (!ready || current || !code.trim()) return true
  current = {code, node: element("article", ""), output: element("pre", "")}
  status("Running…")
  worker.postMessage({code, smart})
  return true
}
function stop() {
  if (!current) return false
  worker.postMessage({stop: true})
  status("Stopping…")
  run.disabled = true
  return true
}
function receive(reply) {
  if (reply.names) editor.setNames(reply.names, session)
  if (reply.ready) {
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
  const {code, node, output} = current
  if (reply.incomplete) {
    if (editor.text() === code) editor.continueLine()
  } else {
    if (!node.isConnected) {
      $("#empty").hidden = true
      node.append(element("pre", code, "source"), output)
      log.append(node)
      editor.remember(code, expanded() || editor.text() !== code)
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
function boot() {
  worker?.terminate()
  current = null
  ready = false
  status("Loading…")
  editor.setNames([], session)
  worker = new Worker("worker.mjs?mode=" + session)
  worker.onmessage = ({data}) => receive(data)
  worker.onerror = event => receive({fatal: event.message || "Worker failed"})
}
run.onclick = () => current ? stop() : submit(false)
$("#clear").onclick = clear
$("#history").onclick = () => search()
$("#samples").onclick = () => search(true)
mode.onchange = () => {
  if ((current || editor.history.length) && !confirm("Start a new session? This discards definitions and output, keeping your draft and history.")) {
    mode.value = session
    return
  }
  session = mode.value
  boot()
  clear()
}
$("#reset").onclick = () => {
  if (!confirm("Stop execution and discard all definitions? Input history will remain.")) return
  boot()
  clear()
}
boot()
editor.focus()
