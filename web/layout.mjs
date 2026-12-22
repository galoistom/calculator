const $ = selector => document.querySelector(selector)
const workspace = $("#workspace"), divider = $("#divider")
const narrow = matchMedia("(max-width: 720px)")

export function read(key, fallback) {
  try { return JSON.parse(localStorage.getItem("scheme." + key)) ?? fallback }
  catch { return fallback }
}
export function write(key, value) {
  try {
    localStorage.setItem("scheme." + key, JSON.stringify(value))
    return true
  } catch { return false }
}

let solo = ""
function layout() {
  const key = narrow.matches ? "mobile" : "desktop"
  const direction = read(key, narrow.matches ? "rows" : "columns")
  arrange(direction)
}
function arrange(direction) {
  solo = ""
  workspace.dataset.direction = direction
  for (const id of ["columns", "rows"]) {
    $("#" + id).setAttribute("aria-pressed", id === direction)
  }
  divider.setAttribute("aria-orientation", direction === "columns" ? "vertical" : "horizontal")
  resize(read(direction, 50))
  maximize("")
}
function resize(percent) {
  const ratio = Math.max(20, Math.min(80, Math.round(percent)))
  workspace.style.setProperty("--ratio", ratio + "%")
  divider.setAttribute("aria-valuenow", ratio)
}
function persist() {
  write(workspace.dataset.direction, Number(divider.getAttribute("aria-valuenow")))
}
function maximize(pane) {
  solo = pane
  divider.hidden = !!solo
  workspace.classList.toggle("solo", !!solo)
  for (const id of ["source", "repl"]) {
    $("#" + id).hidden = !!solo && id !== solo
    const button = $("#" + id + " nav button:last-child")
    button.setAttribute("aria-pressed", solo === id)
    button.title = solo === id ? "Restore split view" : id === "source" ? "Maximize source editor" : "Maximize REPL"
    button.setAttribute("aria-label", button.title)
  }
}
export function revealRepl() {
  if (solo === "source") maximize("")
}
for (const id of ["columns", "rows"]) {
  $("#" + id).onclick = () => {
    write(narrow.matches ? "mobile" : "desktop", id)
    arrange(id)
  }
}
$("#maxSource").onclick = () => maximize(solo ? "" : "source")
$("#maxRepl").onclick = () => maximize(solo ? "" : "repl")
divider.onpointerdown = event => {
  if (event.button !== 0) return
  divider.setPointerCapture(event.pointerId)
}
divider.onpointermove = event => {
  if (!divider.hasPointerCapture(event.pointerId)) return
  const rect = workspace.getBoundingClientRect()
  resize(100 * (workspace.dataset.direction === "columns"
    ? (event.clientX - rect.left) / rect.width
    : (event.clientY - rect.top) / rect.height))
}
divider.onlostpointercapture = persist
divider.ondblclick = () => { resize(50); persist() }
divider.onkeydown = event => {
  const delta = {ArrowLeft: -5, ArrowUp: -5, ArrowRight: 5, ArrowDown: 5}[event.key]
  if (!delta) return
  event.preventDefault()
  resize(Number(divider.getAttribute("aria-valuenow")) + delta)
  persist()
}
function theme(dark) {
  document.documentElement.classList.toggle("dark", dark)
  const toggle = $("#theme")
  toggle.setAttribute("aria-pressed", dark)
  const label = dark ? "Switch to light theme" : "Switch to Dracula dark theme"
  toggle.title = label
  toggle.setAttribute("aria-label", label)
  const meta = document.querySelector('meta[name="theme-color"]')
  if (meta) meta.setAttribute("content", dark ? "#282a36" : "#f8f8f2")
}
$("#theme").onclick = () => {
  const dark = !document.documentElement.classList.contains("dark")
  theme(dark)
  write("dark", dark)
}
theme(read("dark", true))
narrow.addEventListener("change", layout)
layout()
