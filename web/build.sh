set -eu
mkdir -p dist
cp index.html style.css worker.mjs dist/
cp -f "$(go env GOROOT)/lib/wasm/wasm_exec.js" dist/
chmod u+w dist/wasm_exec.js
esbuild app.mjs --bundle --minify --outfile=dist/app.js
cd ..
GOOS=js GOARCH=wasm go build -o web/dist/calc.wasm .
