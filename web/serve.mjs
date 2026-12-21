#!/usr/bin/env node
import {spawnSync} from "node:child_process"
import fs from "node:fs"
import {readFile} from "node:fs/promises"
import http from "node:http"
import path from "node:path"
import {fileURLToPath} from "node:url"
import {promisify} from "node:util"
import zlib from "node:zlib"

const gzip = promisify(zlib.gzip)
const webDir = path.dirname(fileURLToPath(import.meta.url))
const distDir = path.join(webDir, "dist")
const requiredFiles = ["index.html", "style.css", "app.js", "worker.mjs", "wasm_exec.js", "calc.wasm"]
const mimeTypes = {
  html: "text/html; charset=utf-8",
  css: "text/css; charset=utf-8",
  js: "text/javascript; charset=utf-8",
  mjs: "text/javascript; charset=utf-8",
  wasm: "application/wasm",
}

function usage() {
  return `Usage: serve.mjs [options]

Options:
  --host <addr>   Bind host (default: HOST env or 127.0.0.1)
  --port <port>   Bind port, 0 for ephemeral (default: PORT env or 8000)
  --build         Force running "npm run build" before serving
  --no-build      Never auto-build; fail if required files in web/dist/ are missing
  -h, --help      Show this help message
`
}

function parseArgs(argv) {
  let host = process.env.HOST || "127.0.0.1"
  let portRaw = process.env.PORT || "8000"
  let forceBuild = false
  let noBuild = false

  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i]
    if (arg === "-h" || arg === "--help") {
      process.stdout.write(usage())
      process.exit(0)
    } else if (arg === "--build") {
      forceBuild = true
    } else if (arg === "--no-build") {
      noBuild = true
    } else if (arg === "--host") {
      if (i + 1 >= argv.length) {
        console.error("Missing value for --host")
        process.exit(1)
      }
      host = argv[++i]
    } else if (arg.startsWith("--host=")) {
      host = arg.slice("--host=".length)
    } else if (arg === "--port") {
      if (i + 1 >= argv.length) {
        console.error("Missing value for --port")
        process.exit(1)
      }
      portRaw = argv[++i]
    } else if (arg.startsWith("--port=")) {
      portRaw = arg.slice("--port=".length)
    } else {
      console.error(`Unknown option: ${arg}\n${usage()}`)
      process.exit(1)
    }
  }

  if (forceBuild && noBuild) {
    console.error("Cannot combine --build and --no-build")
    process.exit(1)
  }

  const port = Number(portRaw)
  if (!Number.isInteger(port) || port < 0 || port > 65535) {
    console.error(`Invalid port: ${portRaw} (must be an integer in 0..65535)`)
    process.exit(1)
  }

  return {host, port, forceBuild, noBuild}
}

function missingDistFiles() {
  return requiredFiles.filter(name => !fs.existsSync(path.join(distDir, name)))
}

function ensureBuilt({forceBuild, noBuild}) {
  const missing = missingDistFiles()
  if (noBuild) {
    if (missing.length > 0) {
      console.error(`Missing built file(s) in ${distDir}: ${missing.join(", ")}`)
      console.error("Run `cd web && npm run build` first.")
      process.exit(1)
    }
    return
  }

  if (!forceBuild && missing.length === 0) {
    return
  }

  const esbuildBin = path.join(webDir, "node_modules/.bin/esbuild")
  if (!fs.existsSync(esbuildBin)) {
    console.error(`Missing ${esbuildBin}. Run \`cd web && npm ci\` first.`)
    process.exit(1)
  }

  const res = spawnSync("npm", ["run", "build"], {cwd: webDir, stdio: "inherit"})
  if (res.status !== 0) {
    process.exit(res.status ?? 1)
  }
}

const opts = parseArgs(process.argv.slice(2))
ensureBuilt(opts)

const server = http.createServer(async (req, res) => {
  const method = req.method || "GET"
  if (method !== "GET" && method !== "HEAD") {
    res.writeHead(405, {Allow: "GET, HEAD"})
    res.end()
    return
  }

  let pathname
  try {
    pathname = new URL(req.url || "/", "http://localhost").pathname
  } catch {
    res.writeHead(400).end()
    return
  }

  const name = pathname === "/" ? "index.html" : pathname.slice(1)
  if (!/^[\w.-]+$/.test(name)) {
    res.writeHead(404).end()
    return
  }

  let data
  try {
    data = await readFile(path.join(distDir, name))
  } catch (err) {
    if (err && err.code === "ENOENT") {
      res.writeHead(404).end()
      return
    }
    res.writeHead(500).end()
    return
  }

  const ext = path.extname(name).slice(1).toLowerCase()
  const headers = {
    "Content-Type": mimeTypes[ext] || "application/octet-stream",
    "Cache-Control": "no-cache",
    "X-Content-Type-Options": "nosniff",
    "Vary": "Accept-Encoding",
  }

  let body = data
  const acceptEncoding = String(req.headers["accept-encoding"] || "")
  if (/\bgzip\b/i.test(acceptEncoding)) {
    body = await gzip(data)
    headers["Content-Encoding"] = "gzip"
  }
  headers["Content-Length"] = String(body.length)

  res.writeHead(200, headers)
  res.end(method === "HEAD" ? undefined : body)
})

function shutdown() {
  server.close(() => process.exit(0))
}
process.on("SIGINT", shutdown)
process.on("SIGTERM", shutdown)

server.listen(opts.port, opts.host, () => {
  const addr = server.address()
  const boundPort = typeof addr === "object" && addr ? addr.port : opts.port
  const displayHost = opts.host.includes(":") ? `[${opts.host}]` : opts.host
  console.log(`Serving ${distDir} at http://${displayHost}:${boundPort}/`)
})
