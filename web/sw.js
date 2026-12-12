// The service worker of the installed app. The browser runs it apart from
// the page and passes it the page's requests for files. It keeps a copy of
// the interface (HTML, CSS, JavaScript, icons), so that the app opens also
// without a connection, and at once when the server is slow to answer.
//
// The mail is never kept here: requests to /api/ go to the server as if
// there were no worker, so nothing of it lies in the browser's storage.
// It also shows the notifications of new mail, see the end.

// A new name throws the old copies away (see activate).
const CACHE = "mail-interface-3";
// What the page leaves here for the worker: the language (see words).
const SETTINGS = "mail-settings";
const FILES = [
  "/",
  "/app.css",
  "/app.js",
  "/i18n.js",
  "/i18n/en.json",
  "/theme.js",
  "/manifest.webmanifest",
  "/icon.svg",
  "/icon-192.png",
];

// How long the network may take before the kept copy is used instead.
const PATIENCE = 3000; // ms

self.addEventListener("install", (event) => {
  event.waitUntil(
    caches
      .open(CACHE)
      .then((cache) => cache.addAll(FILES))
      .then(() => self.skipWaiting()), // replace the old worker at once
  );
});

self.addEventListener("activate", (event) => {
  event.waitUntil(
    caches
      .keys()
      .then((names) => Promise.all(names.filter((n) => n !== CACHE && n !== SETTINGS).map((n) => caches.delete(n))))
      .then(() => self.clients.claim()), // also for pages open already
  );
});

self.addEventListener("fetch", (event) => {
  const request = event.request;
  const url = new URL(request.url);
  if (request.method !== "GET" || url.origin !== self.location.origin || url.pathname.startsWith("/api/")) {
    return; // not answered here: the browser asks the server itself
  }
  event.respondWith(networkFirst(request));
});

// networkFirst asks the server, so a new version of the interface shows at
// once, and keeps what it answers. Without a connection, or when the server
// takes longer than PATIENCE, the kept copy answers.
async function networkFirst(request) {
  const cache = await caches.open(CACHE);
  const fromNetwork = fetch(request).then((response) => {
    if (response.ok) {
      cache.put(request, response.clone());
    }
    return response;
  });
  const kept = () =>
    cache.match(request, { ignoreSearch: true }).then((r) => r ?? (request.mode === "navigate" ? cache.match("/") : undefined));

  const late = new Promise((resolve) => setTimeout(resolve, PATIENCE, "late"));
  try {
    const first = await Promise.race([fromNetwork, late]);
    if (first !== "late") {
      return first;
    }
    return (await kept()) ?? (await fromNetwork);
  } catch {
    return (await kept()) ?? Response.error();
  }
}

// --- Notifications of new mail ------------------------------------------------------

// words returns t(key, vars) for the language of the interface: the page
// leaves it in the SETTINGS cache, since a worker cannot read localStorage.
// The texts are those of i18n/<code>.json, from the kept copy or the
// server, with English for what a language lacks. A smaller twin of
// i18n.js's t, which a worker that is no module cannot import.
async function words() {
  let lang = "en";
  try {
    const saved = await (await caches.open(SETTINGS)).match("/language");
    const code = saved ? await saved.text() : "";
    if (/^[a-z]{2}$/.test(code)) {
      lang = code;
    }
  } catch {
    // No language kept: English.
  }
  const load = async (code) => {
    try {
      const res = (await caches.match(`/i18n/${code}.json`)) ?? (await fetch(`/i18n/${code}.json`));
      return res.ok ? await res.json() : {};
    } catch {
      return {};
    }
  };
  const [english, own] = await Promise.all([load("en"), lang === "en" ? {} : load(lang)]);
  const plurals = new Intl.PluralRules(lang);
  return (key, vars = {}) => {
    let value = own[key] ?? english[key] ?? key;
    if (typeof value === "object") {
      value = value[plurals.select(vars.n ?? 0)] ?? value.other;
    }
    return value.replace(/\{(\w+)\}/g, (whole, name) => (name in vars ? String(vars[name]) : whole));
  };
}

// After a sync that brought new mail the server sends a push (see
// internal/notify), and the browser wakes this worker for it, also when no
// page of the app is open. It must show a notification for every push:
// browsers stop delivering to sites that take pushes without showing one.

const ICON = "/icon-192.png";
const SHOWN = 5; // messages named in one notification

self.addEventListener("push", (event) => {
  let data = {};
  try {
    data = event.data?.json() ?? {};
  } catch {
    // Not JSON: still shown, as new mail.
  }
  event.waitUntil(showPush(data));
});

// showPush shows what the server sent. One notification per account: mail
// that comes while an earlier notification is still there joins it, so it
// says "3 new messages" instead of the newest one hiding the others.
async function showPush(data) {
  const t = await words();
  if (data.test) {
    // The test when notifications are turned on.
    return self.registration.showNotification(t("push.testTitle"), {
      body: t("push.testBody"),
      tag: data.tag ?? "test",
      icon: ICON,
      data: { url: data.url ?? "#/" },
    });
  }
  if (data.title) {
    // A message in its own words, such as the test when they are turned on.
    return self.registration.showNotification(data.title, {
      body: data.body ?? "",
      tag: data.tag ?? "message",
      icon: ICON,
      data: { url: data.url ?? "#/" },
    });
  }
  const tag = data.tag ?? "mail";
  const [earlier] = (await self.registration.getNotifications?.({ tag })) ?? [];
  const before = earlier?.data ?? {};
  const count = (data.count ?? 1) + (before.count ?? 0);
  const messages = [...(data.messages ?? []), ...(before.messages ?? [])].slice(0, SHOWN);

  const one = count === 1 && messages.length === 1;
  // The server leaves an unknown sender and a missing subject empty.
  const from = (m) => m.from || t("msg.unknownSender");
  const subject = (m) => m.subject || t("msg.noSubject");
  const title = one ? from(messages[0]) : count === 1 ? t("push.newMail") : t("push.newMessages", { n: count });
  const body = one ? subject(messages[0]) : messages.map((m) => `${from(m)}: ${subject(m)}`).join("\n");
  return self.registration.showNotification(title, {
    body,
    tag,
    renotify: true, // a sound and a buzz again, though it replaces the earlier one
    icon: ICON,
    data: { count, messages, url: one ? messages[0].url : (data.url ?? "#/") },
  });
}

// A click opens the message, or the inbox when there were several: in the
// app's window if one is open, else in a new one.
self.addEventListener("notificationclick", (event) => {
  event.notification.close();
  let where = event.notification.data?.url;
  if (typeof where !== "string" || !where.startsWith("#/")) {
    where = "#/";
  }
  event.waitUntil(openApp(where));
});

async function openApp(where) {
  // Only windows of this site, open or not yet run by this worker.
  const windows = await self.clients.matchAll({ type: "window", includeUncontrolled: true });
  const open = windows.find((w) => w.focused) ?? windows[0];
  if (open) {
    open.postMessage({ open: where }); // app.js goes there
    return open.focus();
  }
  return self.clients.openWindow("/" + where);
}

// Some browsers renew a subscription now and then. The server must learn
// the new one, or the notifications stop without a word.
self.addEventListener("pushsubscriptionchange", (event) => {
  event.waitUntil(renew(event));
});

async function renew(event) {
  let sub = event.newSubscription;
  if (!sub) {
    const answer = await fetch("/api/push/key");
    const { key } = await answer.json();
    const bytes = Uint8Array.from(atob(key.replaceAll("-", "+").replaceAll("_", "/")), (c) => c.charCodeAt(0));
    sub = await self.registration.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: bytes });
  }
  await fetch("/api/push/subscription", {
    method: "PUT",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(sub.toJSON()),
  });
}
