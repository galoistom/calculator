// Share the compiled program, never its mutable WebAssembly.Instance or memory.
let compiled
export function runtime(mode, analysis = false) {
  const worker = new Worker("worker.mjs")
  compiled ??= WebAssembly.compileStreaming(fetch("calc.wasm")).catch(error => {
    compiled = null
    throw error
  })
  compiled.then(module => worker.postMessage({module, mode, analysis}))
    .catch(error => worker.onerror?.({message: String(error)}))
  return worker
}
