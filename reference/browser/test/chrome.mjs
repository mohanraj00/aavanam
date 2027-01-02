// Start headless Chrome over the Chrome DevTools Protocol, with no npm package (Node.js 22 or later).
// Serve `reference/browser/` and the SQLite WebAssembly folder on 127.0.0.1, open the test page, and give a
// function that evaluates an expression in the page.
//
// Environment: CHROME_BIN (the Chrome binary; else a usual path), AAVANAM_SQLITE_DIR (the folder that has
// `jswasm/sqlite3.mjs`, from fetch_sqlite.mjs).

import { spawn } from 'node:child_process';
import { existsSync, mkdtempSync, rmSync } from 'node:fs';
import { readFile } from 'node:fs/promises';
import http from 'node:http';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const HERE = path.dirname(fileURLToPath(import.meta.url));
const BROWSER = path.resolve(HERE, '..');
const TYPES = { '.mjs': 'text/javascript', '.js': 'text/javascript', '.html': 'text/html', '.wasm': 'application/wasm', '.json': 'application/json' };

function chromeBinary() {
  if (process.env.CHROME_BIN) return process.env.CHROME_BIN;
  const known = ['/usr/bin/google-chrome', '/usr/bin/google-chrome-stable', '/usr/bin/chromium', '/usr/bin/chromium-browser',
    '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome'];
  const found = known.find((p) => existsSync(p));
  if (!found) throw new Error('set CHROME_BIN to the Chrome binary');
  return found;
}

// A static file server for two folders: `/sqlite/` and the rest under reference/browser/.
function serve(sqliteDir) {
  const server = http.createServer(async (req, res) => {
    const url = new URL(req.url, 'http://127.0.0.1');
    const [base, rel] = url.pathname.startsWith('/sqlite/') ? [sqliteDir, url.pathname.slice(8)] : [BROWSER, url.pathname.slice(1)];
    const file = path.resolve(base, decodeURIComponent(rel));
    if (!file.startsWith(path.resolve(base) + path.sep)) {
      res.writeHead(403).end();
      return;
    }
    try {
      const body = await readFile(file);
      res.writeHead(200, { 'content-type': TYPES[path.extname(file)] ?? 'application/octet-stream', 'cache-control': 'no-store' });
      res.end(body);
    } catch {
      res.writeHead(404).end();
    }
  });
  return new Promise((resolve) => server.listen(0, '127.0.0.1', () => resolve(server)));
}

class Session {
  constructor(socket) {
    this.socket = socket;
    this.next = 1;
    this.waiting = new Map();
    socket.onmessage = (event) => {
      const message = JSON.parse(event.data);
      const w = message.id && this.waiting.get(message.id);
      if (!w) return;
      this.waiting.delete(message.id);
      if (message.error) w.reject(new Error(message.error.message));
      else w.resolve(message.result);
    };
  }

  send(method, params = {}, sessionId = undefined) {
    const id = this.next++;
    return new Promise((resolve, reject) => {
      this.waiting.set(id, { resolve, reject });
      this.socket.send(JSON.stringify({ id, method, params, sessionId }));
    });
  }
}

// Start Chrome and open the test page. Return {evaluate(expression), close(), origin, profile}.
export async function start({ page = 'test/page.html' } = {}) {
  const sqliteDir = process.env.AAVANAM_SQLITE_DIR;
  if (!sqliteDir || !existsSync(path.join(sqliteDir, 'jswasm', 'sqlite3.mjs'))) {
    throw new Error('set AAVANAM_SQLITE_DIR to the folder of the SQLite WebAssembly build (fetch_sqlite.mjs)');
  }
  const server = await serve(path.resolve(sqliteDir));
  const profile = mkdtempSync(path.join(os.tmpdir(), 'aavanam-chrome-'));
  const chrome = spawn(chromeBinary(), ['--headless=new', '--remote-debugging-port=0', `--user-data-dir=${profile}`,
    '--no-first-run', '--no-default-browser-check', '--disable-extensions', 'about:blank'], { stdio: ['ignore', 'ignore', 'pipe'] });
  const endpoint = await new Promise((resolve, reject) => {
    let text = '';
    chrome.stderr.on('data', (chunk) => {
      text += chunk;
      const m = /DevTools listening on (ws:\/\/\S+)/.exec(text);
      if (m) resolve(m[1]);
    });
    chrome.on('exit', (code) => reject(new Error(`Chrome stopped with code ${code}: ${text.slice(-1000)}`)));
  });
  const socket = new WebSocket(endpoint);
  await new Promise((resolve, reject) => {
    socket.onopen = resolve;
    socket.onerror = () => reject(new Error('no DevTools connection'));
  });
  const cdp = new Session(socket);
  const { targetId } = await cdp.send('Target.createTarget', { url: 'about:blank' });
  const { sessionId } = await cdp.send('Target.attachToTarget', { targetId, flatten: true });
  const origin = `http://127.0.0.1:${server.address().port}`;
  await cdp.send('Page.navigate', { url: `${origin}/${page}` }, sessionId);

  async function evaluate(expression) {
    const out = await cdp.send('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true }, sessionId);
    if (out.exceptionDetails) {
      const d = out.exceptionDetails;
      throw new Error(d.exception?.description ?? d.text);
    }
    return out.result.value;
  }

  for (let i = 0; ; i++) { // wait for the page module: it sets window.ready, or window.failed
    const state = await evaluate('window.failed ? "failed: " + window.failed : window.ready === true ? "ready" : "wait"').catch(() => 'wait');
    if (state === 'ready') break;
    if (state.startsWith('failed')) throw new Error(state);
    if (i > 300) throw new Error('the test page did not start in 30 s');
    await new Promise((r) => setTimeout(r, 100));
  }

  async function close() {
    socket.close();
    chrome.kill();
    await new Promise((r) => chrome.once('exit', r)).catch(() => {});
    server.close();
    // Child processes of Chrome can write to the profile after the main process exits, so the removal tries
    // again (ENOTEMPTY). A profile that stays is a temporary folder, not a failed test.
    try {
      rmSync(profile, { recursive: true, force: true, maxRetries: 10, retryDelay: 200 });
    } catch (e) {
      process.stderr.write(`chrome.mjs: the profile ${profile} stays: ${e.message}\n`);
    }
  }
  return { evaluate, close, origin, profile };
}
