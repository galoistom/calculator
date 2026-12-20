import assert from "node:assert/strict"
import {createServer} from "node:http"
import {readFile} from "node:fs/promises"
import {chromium} from "playwright"

const mime = {js: "text/javascript", mjs: "text/javascript", wasm: "application/wasm",
  css: "text/css", html: "text/html"}
const server = createServer(async (req, res) => {
  const name = req.url === "/" ? "index.html" : req.url.slice(1)
  if (!/^[\w.-]+$/.test(name)) return res.writeHead(404).end()
  try {
    const data = await readFile("dist/" + name)
    res.writeHead(200, {"Content-Type": mime[name.split(".").at(-1)]}).end(data)
  } catch { res.writeHead(404).end() }
})
const browser = await chromium.launch()
try {
  await new Promise(resolve => server.listen(0, "127.0.0.1", resolve))
  const page = await browser.newPage()
  const errors = []
  page.on("pageerror", error => errors.push(error.message))
  page.on("console", msg => { if (msg.type() === "error") errors.push(msg.text()) })
  await page.goto("http://127.0.0.1:" + server.address().port)
  await page.waitForSelector("#run:enabled")
  const input = page.locator(".cm-content")
  const press = key => input.press(key)
  async function submit(code) {
    const count = await page.locator(".tools").count()
    await input.focus()
    await press("Control+a")
    await page.keyboard.insertText(code)
    await press("Enter")
    await page.waitForFunction(n => document.querySelectorAll(".tools").length > n, count)
  }
  for (const width of [320, 768, 1024, 1440]) {
    await page.setViewportSize({width, height: 700})
    assert(await page.evaluate(() => document.body.scrollWidth <= innerWidth))
  }
  await page.keyboard.insertText("(+ 2")
  await press("Enter")
  await input.locator(".cm-line").nth(1).waitFor()
  await page.keyboard.insertText("3)")
  await press("Enter")
  await page.getByText("5", {exact:true}).waitFor()
  await submit("(define x 42)")
  await submit('(begin (display "error: plain text") x)')
  assert.equal(await page.locator(".value").last().textContent(), "42")
  assert.equal(await page.locator(".error").count(), 0)
  await submit(")")
  assert.equal(await page.locator(".error").count(), 1)
  await page.keyboard.insertText("draft\nsecond")
  await press("ArrowUp")
  assert.match(await input.textContent(), /draft/)
  await press("ArrowUp")
  assert.equal(await input.textContent(), ")")
  await press("ArrowDown")
  assert.match(await input.textContent(), /draft/)
  await press("Control+a")
  await page.keyboard.insertText("(let loop () (loop))")
  await press("Enter")
  await page.getByText("Stop", {exact:true}).click()
  await page.getByText("Interrupted").waitFor()
  await page.click("#clear")
  await submit("x")
  assert.equal(await page.locator(".value").textContent(), "42")
  await page.click("#history")
  await page.fill("input", "define x")
  await page.click("#matches button")
  assert.equal(await input.textContent(), "(define x 42)")
  await press("Control+a")
  await page.keyboard.insertText("(+ 1")
  await press("Control+Enter")
  await page.waitForSelector(".error")
  page.once("dialog", dialog => dialog.accept())
  await page.click("#reset")
  await page.waitForSelector("#run:enabled")
  await submit("x")
  await page.waitForSelector(".error")
  assert.deepEqual(errors, [])
} finally {
  await browser.close()
  server.close()
}
