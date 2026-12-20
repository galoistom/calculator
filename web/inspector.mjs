import {runtime} from "./runtime.mjs"
const $ = selector => document.querySelector(selector)

// Every request owns its worker. Macros can mutate even the parent library
// or loop forever. A superseded request must never annotate newer text.
function analysisJob() {
  let timer, worker
  function cancel() {
    clearTimeout(timer)
    worker?.terminate()
    worker = null
  }
  function start(mode, op, code, done, delay = 400) {
    cancel()
    timer = setTimeout(() => {
      const task = runtime(mode, true)
      worker = task
      function finish(reply) {
        if (task !== worker) return
        cancel()
        done(reply)
      }
      timer = setTimeout(() => finish({error: "Analysis timed out"}), 10000)
      task.onerror = event => finish({error: event.message || "Analysis worker failed"})
      task.onmessage = ({data}) => {
        if (data.ready) task.postMessage({op, code})
        else finish(data.fatal ? {error: data.fatal} : data)
      }
    }, delay)
  }
  return {start, cancel}
}

function bindingList(rows) {
  const fragment = document.createDocumentFragment()
  const query = $("#filter").value.trim().toLowerCase()
  for (const library of [false, true]) {
    const section = document.createElement("details")
    const entries = rows.filter(row => row.library === library && row.name.toLowerCase().includes(query))
    if (library && !entries.length) continue
    const summary = document.createElement("summary")
    summary.textContent = (library ? "Library & built-ins" : "Session") + " · " + entries.length
    section.open = !library || !!query
    section.append(summary)
    for (const {name, kind, value, signature} of entries) {
      const line = document.createElement("div")
      for (const [tag, text] of [["strong", name], ["small", kind], ["code", [value, signature].filter(Boolean).join("  ")]]) {
        const cell = document.createElement(tag)
        cell.textContent = text
        line.append(cell)
      }
      section.append(line)
    }
    fragment.append(section)
  }
  $("#bindings").replaceChildren(fragment)
}

export function createInspector(program, editor) {
  const live = $("#live"), diagnosis = $("#diagnosis"), panel = $("#inspector")
  const operation = $("#operation"), target = $("#target"), result = $("#result")
  const lint = analysisJob(), inspect = analysisJob()
  let mode, library = [], rows = [], inferred = [], location
  function hints() {
    const signatures = new Map()
    for (const row of rows) {
      const detail = row.signature || (row.kind === "Procedure" && row.value)
      if (detail) signatures.set(row.name, detail)
    }
    const names = rows.map(row => row.name)
    editor.setNames(names, mode, signatures)
    program.setNames(names, mode, new Map([...signatures, ...inferred]))
    editor.updateHint()
    program.updateHint()
  }
  function bindings(users, catalog = library) {
    library = catalog
    const visible = new Map()
    for (const row of library) visible.set(row.name, {...row, library: true})
    for (const row of users) visible.set(row.name, {...row, library: false})
    rows = [...visible.values()].sort((a, b) => a.name.localeCompare(b.name))
    hints()
    if (!panel.hidden && operation.value === "environment") bindingList(rows)
  }
  function check() {
    lint.cancel()
    inferred = []
    hints()
    location = program.diagnose("")
    diagnosis.disabled = true
    diagnosis.classList.remove("error")
    diagnosis.textContent = live.checked ? "Checking…" : live.disabled ? "Requires standard library" : "Off"
    diagnosis.title = ""
    if (!live.checked) return
    lint.start(mode, "types", program.text(), ({error, text, signatures}) => {
      inferred = signatures || []
      hints()
      location = program.diagnose(error || "")
      diagnosis.disabled = location == null
      diagnosis.classList.toggle("error", !!error)
      diagnosis.textContent = error || (text ? "✓ " + text : "No expressions")
      diagnosis.title = diagnosis.textContent
    })
  }
  diagnosis.onclick = () => program.jump(location)
  live.onchange = check

  function refresh(delay = 0) {
    inspect.cancel()
    if (panel.hidden) return
    const env = operation.value === "environment"
    $("#bindings").hidden = $("#filter").hidden = !env
    $("#analysis").hidden = target.hidden = $("#refresh").hidden = env
    if (env) return bindingList(rows)
    const selection = target.value === "selection"
    const {from, to} = program.selection()
    const source = program.text()
    const code = selection ? source.slice(from, to) : source
    $("#context").textContent = (selection ? "Selection" : "Editor file") + " · isolated from REPL bindings"
    result.classList.remove("error")
    $("#tree").replaceChildren()
    $("#tree").hidden = true
    if (!code.trim()) {
      result.textContent = selection ? "Select code in the editor." : "No expressions"
      return
    }
    result.textContent = "Analyzing…"
    inspect.start(mode, operation.value, code, ({error, text, signatures, tree}) => {
      result.classList.toggle("error", !!error)
      const entries = (signatures || []).sort(([a], [b]) => a.localeCompare(b)).map(([name, type]) => name + " : " + type)
      result.textContent = error || [text || "No expressions", ...entries].join("\n")
      if (tree) renderTree(tree)
    }, delay)
  }
  function show(open) {
    panel.hidden = !open
    $("#log").hidden = open
    $("#inspect").setAttribute("aria-pressed", open)
    $("#transcript").setAttribute("aria-pressed", !open)
    refresh()
    if (!open) $("#log").scrollTop = $("#log").scrollHeight
  }
  $("#inspect").onclick = () => show(true)
  $("#transcript").onclick = () => show(false)
  $("#filter").oninput = () => bindingList(rows)
  operation.onchange = target.onchange = $("#refresh").onclick = () => refresh()
  return {
    bindings,
    transcript() { if (!panel.hidden) show(false) },
    reset(session) {
      if (mode !== session) {
        mode = session
        live.disabled = mode === "bare"
        live.checked = mode === "typed" || mode === "check"
        for (const option of operation.options) {
          option.disabled = live.disabled && /^(types|core-)/.test(option.value)
        }
        if (operation.selectedOptions[0].disabled) operation.value = "environment"
        check()
        refresh()
      }
      bindings([], [])
    },
    changed(docChanged) {
      // A CodeMirror update listener cannot dispatch diagnostics synchronously.
      if (docChanged && live.checked) queueMicrotask(check)
      if (!panel.hidden && operation.value !== "environment" && (docChanged || target.value === "selection")) refresh(400)
    },
  }
}

function renderTree(tree) {
  function draw(node, depth) {
    if (typeof node === "string") {
      const leaf = document.createElement("code")
      leaf.textContent = node
      return leaf
    }
    const branch = document.createElement("details")
    const summary = document.createElement("summary")
    const [open, head] = node
    const label = typeof head === "string" ? head : ""
    summary.textContent = open + label + (node.length > 1 + Number(!!label) ? " …" : "") + (open === "[" ? "]" : ")")
    branch.open = depth < 3
    branch.append(summary)
    for (const child of node.slice(label ? 2 : 1)) branch.append(draw(child, depth + 1))
    return branch
  }
  $("#tree").hidden = false
  $("#tree").replaceChildren(draw(tree, 0))
}
