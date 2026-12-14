// Serve a Godot web export with precompressed brotli (as a CDN would), load it
// in headless Chrome on a throttled connection, and report bytes transferred,
// time until the game's first frame, console errors, and a screenshot.
// usage: node loadtest.mjs <export-dir> <label> [downMbps=10] [latencyMs=40]
// BROTLI_CACHE=<dir> keeps each compressed file by content hash, so a file
// every export shares (the template's index.wasm) is compressed only once.
import { chromium } from 'playwright-core';
import crypto from 'node:crypto';
import http from 'node:http';
import fs from 'node:fs';
import path from 'node:path';
import zlib from 'node:zlib';

const [rawDir, label, mbps = '10', latency = '40'] = process.argv.slice(2);
const dir = path.resolve(rawDir);
const types = { '.html': 'text/html', '.js': 'text/javascript', '.wasm': 'application/wasm', '.pck': 'application/octet-stream', '.png': 'image/png' };
const cache = new Map();
let served = 0;
function brotli(file) {
  const data = fs.readFileSync(file);
  const compress = () => zlib.brotliCompressSync(data, { params: { [zlib.constants.BROTLI_PARAM_QUALITY]: 11 } });
  if (!process.env.BROTLI_CACHE) return compress();
  const kept = path.join(process.env.BROTLI_CACHE, crypto.createHash('sha256').update(data).digest('hex') + '.br');
  if (!fs.existsSync(kept)) {
    fs.mkdirSync(process.env.BROTLI_CACHE, { recursive: true });
    fs.writeFileSync(kept, compress());
  }
  return fs.readFileSync(kept);
}
const server = http.createServer((req, res) => {
  const file = path.join(dir, decodeURIComponent(new URL(req.url, 'http://x').pathname.replace(/^\/$/, '/index.html')));
  if (!file.startsWith(path.resolve(dir)) || !fs.existsSync(file)) { res.writeHead(404).end(); return; }
  if (!cache.has(file)) cache.set(file, brotli(file));
  const body = cache.get(file);
  served += body.length;
  res.writeHead(200, { 'Content-Type': types[path.extname(file)] || 'application/octet-stream', 'Content-Encoding': 'br', 'Content-Length': body.length, 'Cache-Control': 'no-store' });
  res.end(body);
});
await new Promise((r) => server.listen(0, '127.0.0.1', r));
const url = `http://127.0.0.1:${server.address().port}/index.html`;
for (const f of fs.readdirSync(dir)) { const p = path.join(dir, f); if (fs.statSync(p).isFile()) cache.set(p, brotli(p)); }

const browser = await chromium.launch({ executablePath: process.env.CHROME || '/Applications/Google Chrome Canary.app/Contents/MacOS/Google Chrome Canary', args: ['--use-angle=metal', '--enable-unsafe-swiftshader'] });
const page = await browser.newPage({ viewport: { width: 960, height: 640 } });
const cdp = await page.context().newCDPSession(page);
await cdp.send('Network.enable');
await cdp.send('Network.setCacheDisabled', { cacheDisabled: true });
await cdp.send('Network.emulateNetworkConditions', { offline: false, latency: Number(latency), downloadThroughput: (Number(mbps) * 1e6) / 8, uploadThroughput: 5e6 / 8 });
const errors = [];
page.on('console', (m) => { if (m.type() === 'error' || /ERROR|SCRIPT ERROR|not registered|Cannot/i.test(m.text())) errors.push(m.text()); });
page.on('pageerror', (e) => errors.push(String(e)));
page.on('requestfailed', (r) => errors.push('requestfailed ' + r.url() + ' ' + r.failure()?.errorText));
page.on('response', (r) => { if (process.env.DEBUG) console.error(r.status(), r.url()); });

const t0 = Date.now();
await page.goto(url);
// Godot's default shell removes #status once the engine has started.
await page.waitForFunction(() => { const s = document.getElementById('status'); return !s; }, null, { polling: 50, timeout: Number(process.env.TIMEOUT_MS || 120000) });
const ready = Date.now() - t0;
await page.waitForTimeout(1500);
fs.mkdirSync('results', { recursive: true });
await page.screenshot({ path: `results/${label}.png` });
await browser.close();
server.close();
const result = { label, mbps: Number(mbps), latencyMs: Number(latency), transferredBytes: served, readyMs: ready, errors };
fs.writeFileSync(`results/load-${label}.json`, JSON.stringify(result, null, 2));
console.log(JSON.stringify(result));
