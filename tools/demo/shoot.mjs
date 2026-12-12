// Takes the pictures in docs/images from a server filled by tools/demo:
//
//   CHROME=/path/to/chrome node tools/demo/shoot.mjs
//
// It starts Chrome or Chromium headless, logs in as jane, and drives it
// over the DevTools protocol, so it needs Node 22 or newer and nothing
// else. BASE is the server (http://127.0.0.1:8090 unless set) and OUT the
// folder to write to (docs/images). See docs/development.md.
//
// The made-up accounts point at mail servers that do not exist, so the few
// requests that would ask one are answered here instead: the sync status
// (synced two minutes ago), the mailboxes to move to, and a recount for
// the start page.

import { spawn } from "node:child_process";
import { writeFileSync } from "node:fs";
import { join } from "node:path";

const chromePath = process.env.CHROME;
const base = process.env.BASE ?? "http://127.0.0.1:8090";
const out = process.env.OUT ?? "docs/images";
const port = 9333;
if (!chromePath) {
  console.error("Set CHROME to the path of Chrome or Chromium.");
  process.exit(1);
}

// The pictures: file, width and height in CSS pixels, colours, and where.
// Each is taken at twice the size, for sharp text on high-density screens.
const shots = [
  { file: "mail.png", width: 1280, height: 800, theme: "light", hash: "#/mailbox/1/message/1" },
  { file: "dashboard.png", width: 1280, height: 800, theme: "dark", hash: "#/home" },
  { file: "phone.png", width: 390, height: 844, theme: "light", hash: "#/mailbox/1" },
];

// Runs in the page before its own scripts.
const stubs = `
  try { localStorage.setItem("language", "en"); localStorage.removeItem("foldedAccounts"); } catch {}
  const json = (body) => Promise.resolve(new Response(JSON.stringify(body), { headers: { "Content-Type": "application/json" } }));
  const ago = (ms) => new Date(Date.now() - ms).toISOString();
  const realFetch = window.fetch;
  window.fetch = (path, opts) => {
    const p = String(path);
    if (p.startsWith("/api/sync?") && !opts?.method) {
      return json({ running: false, started_at: ago(130000), finished_at: ago(120000), last: { new: 0, updated: 0, removed: 0 }, error: null });
    }
    if (p.startsWith("/api/server/mailboxes")) {
      return json({ mailboxes: ["INBOX", "Receipts", "Travel"].map((name) => ({ name, role: "", selectable: true })) });
    }
    if (p.startsWith("/api/stats/refresh")) {
      return json({});
    }
    return realFetch(path, opts);
  };`;

const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

const chrome = spawn(chromePath, ["--headless", `--remote-debugging-port=${port}`, "--no-sandbox", "about:blank"], { stdio: "ignore" });
try {
  const cdp = await connect();
  for (const shot of shots) {
    await take(cdp, shot);
    console.log(`wrote ${join(out, shot.file)}`);
  }
} finally {
  chrome.kill();
}
process.exit(0);

// connect waits for Chrome and returns a function that sends it a command
// and resolves with the answer.
async function connect() {
  for (let i = 0; i < 50; i++) {
    try {
      const pages = await (await fetch(`http://127.0.0.1:${port}/json`)).json();
      const ws = new WebSocket(pages.find((t) => t.type === "page").webSocketDebuggerUrl);
      await new Promise((resolve, reject) => {
        ws.onopen = resolve;
        ws.onerror = reject;
      });
      let id = 0;
      const waiting = new Map();
      ws.onmessage = (event) => {
        const m = JSON.parse(event.data);
        waiting.get(m.id)?.(m);
        waiting.delete(m.id);
      };
      return (method, params = {}) =>
        new Promise((resolve) => {
          waiting.set(++id, resolve);
          ws.send(JSON.stringify({ id, method, params }));
        });
    } catch {
      await sleep(100);
    }
  }
  throw new Error("Chrome did not start");
}

async function take(cdp, { file, width, height, theme, hash }) {
  await cdp("Page.enable");
  await cdp("Emulation.setDeviceMetricsOverride", { width, height, deviceScaleFactor: 2, mobile: width < 700 });
  await cdp("Emulation.setEmulatedMedia", { features: [{ name: "prefers-color-scheme", value: theme }] });
  await cdp("Page.navigate", { url: base + "/" });
  await sleep(800);
  const login = await cdp("Runtime.evaluate", {
    awaitPromise: true,
    expression: `fetch("/api/login", { method: "POST", headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ username: "jane", password: "demo-password" }) }).then((res) => res.status)`,
  });
  if (login.result?.result?.value !== 200) {
    throw new Error(`could not log in at ${base} as jane; is the server running on a database filled by tools/demo?`);
  }
  const { result } = await cdp("Page.addScriptToEvaluateOnNewDocument", { source: stubs });
  // Away and back, so that the page loads anew, logged in and with the
  // stubs: from base to base#hash would only change the hash.
  await cdp("Page.navigate", { url: "about:blank" });
  await sleep(200);
  await cdp("Page.navigate", { url: base + "/" + hash });
  await sleep(2500);
  const shot = await cdp("Page.captureScreenshot", { format: "png" });
  writeFileSync(join(out, file), Buffer.from(shot.result.data, "base64"));
  await cdp("Page.removeScriptToEvaluateOnNewDocument", { identifier: result.identifier });
}
