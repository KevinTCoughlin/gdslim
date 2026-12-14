// Drive a Godot web export like a player: open the difficulty dropdown, then
// start a game from a fixed seed. Screenshots let builds be compared directly.
// usage: node interact.mjs <export-dir> <label>
import { chromium } from 'playwright-core';
import http from 'node:http';
import fs from 'node:fs';
import path from 'node:path';

const [rawDir, label] = process.argv.slice(2);
const dir = path.resolve(rawDir);
const types = { '.html': 'text/html', '.js': 'text/javascript', '.wasm': 'application/wasm' };
const server = http.createServer((req, res) => {
  const file = path.join(dir, new URL(req.url, 'http://x').pathname.replace(/^\/$/, '/index.html'));
  if (!file.startsWith(dir) || !fs.existsSync(file)) { res.writeHead(404).end(); return; }
  res.writeHead(200, { 'Content-Type': types[path.extname(file)] || 'application/octet-stream' });
  res.end(fs.readFileSync(file));
});
await new Promise((r) => server.listen(0, '127.0.0.1', r));
const browser = await chromium.launch({ executablePath: process.env.CHROME || '/Applications/Google Chrome Canary.app/Contents/MacOS/Google Chrome Canary' });
const page = await browser.newPage({ viewport: { width: 960, height: 640 } });
const errors = [];
page.on('console', (m) => { if (m.type() === 'error' && !/MSAA|render_target_set_msaa/.test(m.text())) errors.push(m.text()); });
page.on('pageerror', (e) => errors.push(String(e)));
await page.goto(`http://127.0.0.1:${server.address().port}/index.html`);
await page.waitForFunction(() => !document.getElementById('status'), null, { polling: 50, timeout: 60000 });
await page.waitForTimeout(800);
await page.mouse.click(420, 174);            // Difficulty dropdown (OptionButton -> PopupMenu)
await page.waitForTimeout(500);
await page.screenshot({ path: `results/${label}-dropdown.png` });
await page.keyboard.press('Escape');
await page.waitForTimeout(300);
await page.mouse.click(535, 174);            // Seed field
await page.keyboard.type('42');
await page.mouse.click(607, 174);            // New Game
await page.waitForTimeout(800);
await page.screenshot({ path: `results/${label}-seed42.png` });
await browser.close();
server.close();
console.log(JSON.stringify({ label, errors }));
