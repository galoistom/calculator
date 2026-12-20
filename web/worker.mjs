// Loaded as a classic worker for Go's wasm_exec.js.
importScripts("wasm_exec.js")
const go = new Go()
self.schemeMode = new URL(location.href).searchParams.get("mode")
self.onWasmReady = names => postMessage({ready: true, names})
WebAssembly.instantiateStreaming(fetch("calc.wasm"), go.importObject)
  .then(({instance}) => go.run(instance))
  .then(() => { throw Error("Interpreter exited") })
  .catch(error => postMessage({fatal: String(error)}))

let timer, started, remaining
function advance(command, code, smart) {
  const reply = calcStep(command, code, smart)
  if (reply.stdout) {
    const chunk = reply.stdout.slice(0, remaining)
    reply.stdout = chunk + (remaining && chunk.length < reply.stdout.length ? "\n… output truncated" : "")
    remaining -= chunk.length
  }
  if (reply.pending) {
    if (command === "start" || reply.stdout) postMessage(reply)
    timer = setTimeout(() => advance("next"), 0)
  } else {
    timer = null
    postMessage({...reply, elapsed: performance.now() - started})
  }
}
self.onmessage = ({data}) => {
  if (data.stop) {
    if (timer == null) return
    clearTimeout(timer)
    return advance("stop")
  }
  if (data.cursor != null) {
    const offset = new TextEncoder().encode(data.code.slice(0, data.cursor)).length
    const form = calcForm(data.code, offset)
    if (form.error) return postMessage({formError: form.error})
    data.code = form.code
    postMessage({form: data.code})
  }
  remaining = 100000
  started = performance.now()
  advance("start", data.code, data.smart)
}
