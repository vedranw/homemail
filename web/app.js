// The mail client's web interface: the list of messages and the open one,
// with buttons that change them. Plain JavaScript, without a framework or a
// build step.
//
// Everything that comes from the API goes into the page as text (textContent,
// or strings passed to append), never as HTML (innerHTML). A subject such as
// "<img src=x onerror=alert(1)>" is then shown as those characters and does
// nothing. A mail's own HTML is only ever shown in the sandboxed iframe of
// index.html, which loads it from the API's sanitizing /html route.
//
// Every text shown comes from t(), in the reader's language; see i18n.js.

import {
  dateLocale,
  hasText,
  language,
  languageNames,
  languages,
  loadLanguage,
  setLanguage,
  t,
  tNodes,
  translatePage,
} from "./i18n.js";

// The texts first: everything below may show some. A module may wait at its
// top level; the page is hidden until the server says who is logged in anyway.
await loadLanguage();
translatePage();

// The service worker words the notifications of new mail, also when no page
// is open. It cannot read localStorage, so the page leaves the language for
// it in a cache of its own (see sw.js).
if ("caches" in window) {
  caches
    .open("mail-settings")
    .then((cache) => cache.put("/language", new Response(language())))
    .catch(() => {});
}

const state = {
  accounts: [], // the mail accounts, the one from .env first, as /api/accounts lists them
  blocked: [], // the senders the user blocked, as /api/blocked lists them
  mailboxes: [], // every synced mailbox of every account with its counts, in navigation order
  mailbox: null, // the mailbox shown, as /api/mailboxes describes it
  listed: null, // id of the mailbox whose list is in the page
  listGen: 0, // counts showMailbox calls; a page that arrives late for an older one is dropped
  loadingGen: null, // the listGen a page is on its way for, or null
  loaded: 0, // how many messages the list holds
  nextCursor: null, // where the next page starts, or null after the last one
  endCursor: null, // where the list ends, also after the last page; null while empty
  olderGen: null, // the listGen older mail is being fetched from the server for, or null
  openId: null, // id of the open message, or null
  current: null, // the open message, as /api/messages/:id answered
  replyAll: false, // the answer form is for Reply all
  moveTargetsFor: null, // "account/mailbox" the Move to list was filled for
  bulkTargetsFor: null, // likewise for the Move to of the ticked messages
  search: null, // the words searched for while the list shows search results
  searchIn: "all", // where the words are looked for: "all" of a message, or only its "from"
  serverSearched: null, // the search (searchKey) the mail servers were last asked
  beforeSearch: null, // the address to go back to when the search is emptied
  page: null, // "home", "accounts" or "users": a page shown instead of the list and message
  username: "", // who is logged in
  admin: false, // they may add and remove users
  signedOut: false, // the login or setup form is up (or on its way), the mail hidden
};

const $ = (id) => document.getElementById(id);
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

// api fetches JSON from our API. On an error status it throws an Error with
// the API's own message, such as "message not found", and the status code.
//
// 401 means the session is gone (logged out elsewhere, expired, password
// changed): the login form takes over.
async function api(path, options = {}) {
  let res;
  try {
    res = await fetch(path, {
      ...options,
      headers: { Accept: "application/json", ...options.headers },
    });
  } catch {
    // No answer at all: no connection, or the server is down. The
    // installed app still opens then (see sw.js), so say it plainly.
    throw new Error(t("error.noConnection"));
  }
  const body = await res.json().catch(() => null);
  if (res.status === 401 && path !== "/api/login") {
    showLogin();
  }
  if (!res.ok) {
    // An error a person may see comes with a code: its text is shown in the
    // reader's language. Others, meant for scripts, stay in English.
    const code = body?.code ? `error.${body.code}` : null;
    const text = code && hasText(code) ? t(code, body.params ?? {}) : body?.error;
    const err = new Error(text ?? `${res.status} ${res.statusText}`);
    err.status = res.status;
    err.body = body; // the whole answer, for errors that say more than one line
    throw err;
  }
  return body;
}

// send makes a changing request (POST, PATCH, DELETE), with body as JSON.
// The API accepts only JSON bodies; a page from another site could not send
// one without the browser asking first, which is part of the CSRF defence.
function send(method, path, body) {
  const options = { method };
  if (body !== undefined) {
    options.headers = { "Content-Type": "application/json" };
    options.body = JSON.stringify(body);
  }
  return api(path, options);
}

// el creates an element. props are set as properties ("class" as className,
// "onclick" and the like as event listeners); children may be elements or
// strings, and append turns strings into text, never into HTML.
function el(tag, props = {}, ...children) {
  const node = document.createElement(tag);
  for (const [key, value] of Object.entries(props)) {
    if (key === "class") {
      node.className = value;
    } else if (key.startsWith("data-")) {
      node.setAttribute(key, value); // such as data-testid, for the UI tests
    } else if (key.startsWith("on")) {
      node.addEventListener(key.slice(2), value);
    } else {
      node[key] = value;
    }
  }
  node.append(...children);
  return node;
}

// icon returns one of the icons drawn in index.html, <symbol id="i-...">.
// SVG elements need their own namespace; createElement would make HTML
// elements of those names, which draw nothing.
const svgNS = "http://www.w3.org/2000/svg";

function icon(name, extraClass = "") {
  const svg = document.createElementNS(svgNS, "svg");
  svg.setAttribute("class", extraClass ? `icon ${extraClass}` : "icon");
  svg.setAttribute("aria-hidden", "true");
  const use = document.createElementNS(svgNS, "use");
  use.setAttribute("href", `#i-${name}`);
  svg.append(use);
  return svg;
}

// flag returns the flag of a language, drawn in index.html (<symbol
// id="flag-de">). Unlike an icon it keeps its own colours.
function flag(code) {
  const svg = document.createElementNS(svgNS, "svg");
  svg.setAttribute("class", "flag");
  svg.setAttribute("aria-hidden", "true");
  const use = document.createElementNS(svgNS, "use");
  use.setAttribute("href", `#flag-${code}`);
  svg.append(use);
  return svg;
}

// setLabel gives a button an icon and a word, in place of what it had.
function setLabel(button, iconName, text, iconClass = "") {
  button.replaceChildren(icon(iconName, iconClass), text);
}

// ask puts a question in the page's own dialog, in place of the browser's
// confirm(): in the look and the language of the page. It resolves to true
// for OK, and to false for Cancel, the × and Escape. A question about what
// cannot be undone (danger) has a red OK and starts on Cancel, so an Enter
// pressed out of habit does no harm.
function ask({ title, text, ok, okIcon = "ok", danger = false }) {
  const dialog = $("ask");
  $("ask-title").textContent = title;
  $("ask-text").textContent = text;
  setLabel($("ask-ok"), okIcon, ok);
  $("ask-ok").className = danger ? "danger" : "primary";
  dialog.returnValue = ""; // Escape leaves it as it is
  dialog.showModal();
  (danger ? $("ask-cancel") : $("ask-ok")).focus();
  return new Promise((resolve) => {
    dialog.addEventListener("close", () => resolve(dialog.returnValue === "ok"), { once: true });
  });
}

// How long a message stays, in ms. An error says more, and may need to be
// read twice.
const noticeTime = 5000;
const errorTime = 10000;
const maxToasts = 3;

// toast shows a short message at the bottom right. It closes by itself
// after time ms, which the bar under it counts down (pausing while the
// pointer is on it), or when its × is clicked.
function toast(text, kind, time) {
  const close = () => box.remove();
  const bar = el("span", { class: "toast-bar", "data-testid": "toast-progress" });
  bar.style.animationDuration = `${time}ms`;
  bar.addEventListener("animationend", close);
  const box = el(
    "div",
    { class: `toast ${kind}`, role: kind === "error" ? "alert" : "status", "data-testid": `toast-${kind}` },
    el("span", { class: "toast-text", "data-testid": "toast-text" }, text),
    el("button", { type: "button", class: "toast-close", "data-testid": "toast-close-button", title: t("toast.close"), ariaLabel: t("toast.close"), onclick: close }, icon("x")),
    bar,
  );
  const list = $("toasts");
  list.append(box);
  while (list.children.length > maxToasts) {
    list.firstElementChild.remove(); // the oldest goes first
  }
  return box;
}

// showError shows what went wrong. Only the latest error stays: an older one
// is about something that is over.
function showError(err) {
  clearError();
  toast(err.message, "error", errorTime);
}

// clearError takes an error away once it no longer applies, such as when
// the user goes elsewhere or tries again.
function clearError() {
  for (const box of $("toasts").querySelectorAll(".toast.error")) {
    box.remove();
  }
}

// showNotice shows a short confirmation, such as that a message was deleted.
function showNotice(text) {
  toast(text, "notice", noticeTime);
}

// Dates in the language of the interface and the time zone of the browser.
const timeFormat = new Intl.DateTimeFormat(dateLocale(), { hour: "2-digit", minute: "2-digit" });
const dayFormat = new Intl.DateTimeFormat(dateLocale(), { day: "numeric", month: "short", year: "numeric" });
const fullFormat = new Intl.DateTimeFormat(dateLocale(), { dateStyle: "full", timeStyle: "short" });

// shortDate shows only the time for mail from today, the date otherwise.
function shortDate(iso) {
  if (!iso) {
    return "";
  }
  const date = new Date(iso);
  const sameDay = date.toDateString() === new Date().toDateString();
  return sameDay ? timeFormat.format(date) : dayFormat.format(date);
}

function senderName(from) {
  return from.name || from.email || t("msg.unknownSender");
}

// recipientNames is who a message went to, for the list: "To: John, Jane".
function recipientNames(to) {
  const names = (to ?? []).map((a) => a.name || a.email);
  return names.length > 0 ? t("msg.toNames", { names: names.join(", ") }) : t("msg.toNobody");
}

// direction is the arrow in front of a listed message: down into the
// mailbox for mail received, up and away for mail sent. All Mail holds both.
function direction(m) {
  return el(
    "span",
    {
      class: m.outgoing ? "dir out" : "dir in",
      title: m.outgoing ? t("dir.sent") : t("dir.received"),
      ariaHidden: "true", // the title and "To:" say it in words
    },
    m.outgoing ? "↗" : "↙",
  );
}

// readMark is the ✓✓ beside mail you sent that a read receipt came back
// for; nothing for other mail.
function readMark(m) {
  return m.read_receipt ? el("span", { class: "read-mark", title: t("receipt.read") }, "✓✓") : "";
}

function addressText(a) {
  return a.name ? `${a.name} <${a.email}>` : a.email;
}

function formatSize(bytes) {
  if (bytes < 1024) {
    return `${bytes} B`;
  }
  if (bytes < 1024 * 1024) {
    return t("size.kb", { size: Math.round(bytes / 1024) });
  }
  return t("size.mb", { size: (bytes / (1024 * 1024)).toLocaleString(dateLocale(), { maximumFractionDigits: 1 }) });
}

// --- The list ---------------------------------------------------------------

// Mailboxes are named and ordered by their role, as Gmail does, whatever the
// server calls them ("[Gmail]/Spam", "Junk E-mail", ...). Mailboxes without a
// role (your own labels) follow, by name.
const roleOrder = ["inbox", "flagged", "important", "outgoing", "sent", "drafts", "archive", "all", "junk", "trash"];
const roleNames = new Set(roleOrder); // each has its name in i18n: mailbox.<role>

// Each kind of mailbox has the usual sign; your own labels and folders a
// folder.
const roleIcons = {
  inbox: "inbox",
  outgoing: "outbox",
  flagged: "star",
  important: "important",
  sent: "send",
  drafts: "draft",
  all: "all-mail",
  archive: "archive",
  junk: "spam",
  trash: "trash",
};

function mailboxIcon(m) {
  if (!m.role) {
    return labelIcon(m);
  }
  return icon(roleIcons[m.role] ?? "folder");
}

// The colours a label can have, as the API names them; "" is none. Each is
// drawn in its own shade for the light and the dark theme (--label-red, ...
// in app.css).
const labelColors = ["", "red", "orange", "yellow", "green", "teal", "blue", "purple", "pink", "gray"];

// labelIcon is a label's sign, a tag in its colour.
function labelIcon(m) {
  return icon("label", m.color ? `label-color label-${m.color}` : "");
}

function mailboxLabel(m) {
  return roleNames.has(m.role) ? t(`mailbox.${m.role}`) : m.name.replace(/^\[Gmail\]\//, "");
}

function sortMailboxes(list) {
  const rank = (m) => (roleOrder.includes(m.role) ? roleOrder.indexOf(m.role) : roleOrder.length);
  return [...list].sort((a, b) => rank(a) - rank(b) || mailboxLabel(a).localeCompare(mailboxLabel(b)));
}

// Unread counts are shown where they mean something: not for All Mail, Sent
// or Trash, which hold read mail as a matter of course.
function showsUnread(m) {
  return !["all", "sent", "trash"].includes(m.role);
}

// inbox is the inbox of the first account, the one #/ shows.
function inbox() {
  const first = state.accounts[0]?.id;
  return state.mailboxes.find((m) => m.account === first && m.role === "inbox") ?? state.mailboxes[0] ?? null;
}

// newMail is the unread mail in the inboxes of all accounts: what the
// header and the tab title count.
function newMail() {
  return state.mailboxes.filter((m) => m.role === "inbox").reduce((sum, m) => sum + m.unread, 0);
}

// With one account the page looks as it did before there were more: no
// account names anywhere.
function manyAccounts() {
  return state.accounts.length > 1;
}

// accountLabel is the name an account goes by: its name, or its address.
function accountLabel(id) {
  const a = state.accounts.find((a) => a.id === id);
  return a ? a.name || a.email : "";
}

// loadAccounts fetches the accounts and fills the choices of an account:
// From in a new message, and the dashboard's.
async function loadAccounts() {
  const { accounts } = await api("/api/accounts");
  state.accounts = accounts;
  drawAccountChoices();
  drawSyncLine(); // an account came or went
}

// drawAccountChoices fills the choices of an account, in their order.
function drawAccountChoices() {
  const accounts = state.accounts;
  const options = () =>
    accounts.map((a) => el("option", { value: String(a.id) }, a.name ? `${a.name} <${a.email}>` : a.email));
  $("compose-from").replaceChildren(...options());
  $("compose-from-row").hidden = !manyAccounts();
  if (!accounts.some((a) => a.id === dash.account)) {
    dash.account = accounts[0]?.id ?? null;
  }
  $("dash-account").replaceChildren(...options());
  $("dash-account").value = String(dash.account);
  $("dash-account").hidden = !manyAccounts();
}

// listHash is the address of the list of the shown mailbox.
function listHash() {
  if (state.search !== null) {
    return searchHash(state.search, state.searchIn);
  }
  return state.mailbox ? `#/mailbox/${state.mailbox.id}` : "#/";
}

// loadMailboxes fetches the mailboxes with their counts and draws the
// navigation. It also refreshes the counts after a change.
async function loadMailboxes() {
  // One request per account, all at once. Each mailbox learns its account.
  const lists = await Promise.all(state.accounts.map((a) => api(`/api/mailboxes?account=${a.id}`)));
  state.mailboxes = state.accounts.flatMap((a, i) =>
    sortMailboxes([...lists[i].mailboxes, ...outgoingView(lists[i].mailboxes), ...archiveView(lists[i].mailboxes)]).map((m) => ({
      ...m,
      account: a.id,
    })),
  );
  if (state.mailbox) {
    state.mailbox = state.mailboxes.find((m) => m.id === state.mailbox.id) ?? state.mailbox;
  }
  showNav();
  showTitles();
  if (state.page === "home") {
    drawHome(); // the counts on the start page are new too
  }
  wizardProgress(); // a newly added account's mailboxes, as they come
}

const refreshCounts = loadMailboxes;

// Two mailboxes of the list are views of others: they are listed from
// their source mailbox, with a parameter (view) that says which messages,
// under the negative of its id, which no mailbox has, and count nothing of
// their own. names are the mailboxes whose sync changes them.

// outgoingView is Outgoing mail, for an account with Sent and Drafts: the
// two in one list, from Sent with ?outgoing=1.
function outgoingView(boxes) {
  const sent = boxes.find((m) => m.role === "sent");
  const drafts = boxes.find((m) => m.role === "drafts");
  if (!sent || !drafts) {
    return [];
  }
  return [{ ...sent, id: -sent.id, role: "outgoing", source: sent.id, view: "outgoing", names: [sent.name, drafts.name], unread: 0 }];
}

// archiveView is, for an account with All Mail and no Archive (Gmail), an
// Archive of its own: All Mail without what is also in the inbox, Sent,
// Drafts, Spam or Trash, which is the mail Gmail calls archived and shows
// in no mailbox.
function archiveView(boxes) {
  const all = boxes.find((m) => m.role === "all");
  if (!all || boxes.some((m) => m.role === "archive")) {
    return [];
  }
  return [{ ...all, id: -all.id, role: "archive", source: all.id, view: "archived", names: [all.name], unread: 0 }];
}

// sourceOf is the mailbox whose messages a mailbox of the list shows: Sent
// or All Mail for the views above, itself for the others.
function sourceOf(mb) {
  return mb.source ?? mb.id;
}

// showNav draws the mailboxes. With more than one account each account's
// mailboxes come under its name. Below the server's own (Inbox, Sent,
// Spam, ...) come the labels, under a heading with a button for a new one.
function showNav() {
  const items = [];
  for (const a of state.accounts) {
    const own = state.mailboxes.filter((m) => m.account === a.id);
    if (manyAccounts()) {
      items.push(accountHeading(a.id));
      if (foldedAccounts.has(a.id)) {
        continue;
      }
    }
    if (own.length === 0) {
      continue; // not synced yet: nothing to put a label on
    }
    items.push(...serverItems(a.id, own.filter((m) => m.role)));
    items.push(labelsHeading(a.id));
    items.push(...own.filter((m) => !m.role).map(navItem));
  }
  $("mailbox-nav").replaceChildren(...items);
}

// The server's own mailboxes are drawn as a small tree: Starred and
// Important under the Inbox, Sent and Drafts under Outgoing mail, which
// folds them away. The others (All Mail, Spam, Trash, ...) follow.
const underInbox = ["flagged", "important"];
const outgoing = ["sent", "drafts"];

// serverItems are the items of an account's mailboxes with a role, which
// sortMailboxes has put in roleOrder.
function serverItems(account, boxes) {
  const of = (roles) => boxes.filter((m) => roles.includes(m.role));
  const out = of(["outgoing"]); // Sent and Drafts in one, see outgoingView
  return [
    ...of(["inbox"]).map((m) => navItem(m)),
    ...branch(of(underInbox)),
    ...out.map((m) => navItem(m)),
    // Under Outgoing mail; without it, on their own.
    ...(out.length > 0 ? branch(of(outgoing)) : of(outgoing).map((m) => navItem(m))),
    ...boxes.filter((m) => !["inbox", "outgoing", ...underInbox, ...outgoing].includes(m.role)).map((m) => navItem(m)),
  ];
}

// branch draws mailboxes as the children of the item above them, joined to
// it by a line; the last one ends the line.
function branch(boxes) {
  return boxes.map((m, i) => navItem(m, i === boxes.length - 1 ? "nav-branch last" : "nav-branch"));
}

// navItem is one mailbox in the list of mailboxes; extraClass places it in
// the tree (see branch).
function navItem(m, extraClass = "") {
  const active = !state.page && m.id === state.mailbox?.id;
  const li = el(
    "li",
    extraClass ? { class: extraClass } : {},
    el(
      "a",
      { class: active ? "nav-item active" : "nav-item", href: `#/mailbox/${m.id}`, "data-testid": "mailbox-item", "data-role": m.role || "" },
      mailboxIcon(m),
      el("span", { class: "nav-name" }, mailboxLabel(m)),
      showsUnread(m) && m.unread > 0 ? el("span", { class: "count" }, String(m.unread)) : "",
    ),
  );
  li.dataset.account = String(m.account); // where a dragged account is dropped
  return li;
}

// labelsHeading is "Labels" above an account's labels, with + for a new one.
function labelsHeading(account) {
  const li = el(
    "li",
    { class: "nav-labels", "data-testid": "labels-heading" },
    el("span", { class: "nav-labels-title" }, t("label.heading")),
    el(
      "button",
      {
        type: "button",
        class: "nav-add",
        "data-testid": "new-label-button",
        title: t("label.new"),
        ariaLabel: t("label.new"),
        onclick: () => openLabelDialog(account),
      },
      icon("plus"),
    ),
  );
  li.dataset.account = String(account);
  return li;
}

// With more than one account, each account's mailboxes can be folded away
// under its name. Which ones are folded is remembered in this browser.
const foldedAccounts = new Set(readFolded());

function readFolded() {
  try {
    const ids = JSON.parse(localStorage.getItem("foldedAccounts") ?? "[]");
    return Array.isArray(ids) ? ids.filter(Number.isInteger) : [];
  } catch {
    return []; // storage blocked, or not what was written: all unfolded
  }
}

function toggleAccount(id) {
  if (!foldedAccounts.delete(id)) {
    foldedAccounts.add(id);
  }
  try {
    localStorage.setItem("foldedAccounts", JSON.stringify([...foldedAccounts]));
  } catch {
    // Storage blocked: folded until the page is closed.
  }
  showNav();
}

// accountHeading is an account's name above its mailboxes, a button that
// folds and unfolds them. Folded, it shows the new mail in its inbox, so
// that is not missed.
function accountHeading(id) {
  const open = !foldedAccounts.has(id);
  const unread = state.mailboxes.find((m) => m.account === id && m.role === "inbox")?.unread ?? 0;
  const button = el(
    "button",
    { type: "button", class: "nav-account", "data-testid": "mailbox-account", title: accountLabel(id), onclick: () => toggleAccount(id) },
    icon("chevron-down", "nav-fold"),
    el("span", { class: "nav-name" }, accountLabel(id)),
    !open && unread > 0 ? el("span", { class: "count" }, String(unread)) : "",
  );
  button.setAttribute("aria-expanded", String(open));
  const li = el("li", { class: "nav-heading" }, button);
  li.dataset.account = String(id);
  return li;
}

// --- The order of the accounts ---------------------------------------------------
//
// The accounts come in an order of the user's choosing, kept on the server
// so that every device shows the same: in the list of mailboxes, in the
// choices of an account, and the first one's inbox is where #/ leads. It is
// changed with the arrows on the Accounts page, or on a computer by
// dragging an account's name in the list of mailboxes onto another's.

// setAccountOrder shows the accounts in the order of ids at once, then
// keeps the order on the server. If the server refuses (an account came or
// went on another device meanwhile), the order it has comes back.
async function setAccountOrder(ids) {
  const place = new Map(ids.map((id, i) => [id, i]));
  state.accounts.sort((a, b) => place.get(a.id) - place.get(b.id));
  // A stable sort: each account's mailboxes stay in their order.
  state.mailboxes.sort((a, b) => place.get(a.account) - place.get(b.account));
  drawAccountChoices();
  showNav();
  if (state.page === "accounts") {
    drawAccounts();
  }
  try {
    await send("PUT", "/api/accounts/order", { ids });
  } catch (err) {
    await reloadAccounts();
    throw err;
  }
}

// moveAccount moves an account by one place, up (-1) or down (+1).
function moveAccount(id, by) {
  const ids = state.accounts.map((a) => a.id);
  const from = ids.indexOf(id);
  const to = from + by;
  if (from < 0 || to < 0 || to >= ids.length) {
    return;
  }
  [ids[from], ids[to]] = [ids[to], ids[from]];
  setAccountOrder(ids).catch(showError);
  // The list is drawn anew: the focus goes to the same arrow of the moved
  // account, or to the other one once it has reached the top or the bottom.
  const arrows = [...($("account-list").querySelector(`li[data-account="${id}"]`)?.querySelectorAll(".account-order button") ?? [])];
  const same = arrows[by < 0 ? 0 : 1];
  (same?.disabled ? arrows[by < 0 ? 1 : 0] : same)?.focus();
}

// Dragging an account's name: with the mouse (or a pen) only, since on a
// touch screen the same gesture scrolls, and on a phone the mailboxes are a
// row to swipe. It starts once the pointer has moved a few pixels, so a
// click still folds the account. Dropped on another account (its name or
// one of its mailboxes), the dragged one takes its place; Escape cancels.
let navDrag = null; // { id, y, moving, target }
let dragJustEnded = false; // the click that ends a drag must not fold

$("mailbox-nav").addEventListener("pointerdown", (event) => {
  const heading = event.target.closest(".nav-heading");
  if (!heading || event.button !== 0 || event.pointerType === "touch" || !manyAccounts()) {
    return;
  }
  navDrag = { id: Number(heading.dataset.account), y: event.clientY, moving: false, target: null };
});

document.addEventListener("pointermove", (event) => {
  if (!navDrag) {
    return;
  }
  if (!navDrag.moving) {
    if (Math.abs(event.clientY - navDrag.y) < 6) {
      return;
    }
    navDrag.moving = true;
    document.body.classList.add("dragging-account");
    markDrag();
  }
  const over = document.elementFromPoint(event.clientX, event.clientY)?.closest("#mailbox-nav li[data-account]");
  const target = over ? Number(over.dataset.account) : null;
  navDrag.target = target === navDrag.id ? null : target;
  markDrag();
});

document.addEventListener("pointerup", () => {
  if (!navDrag) {
    return;
  }
  const { id, moving, target } = navDrag;
  endDrag();
  if (!moving) {
    return; // a click: it folds
  }
  dragJustEnded = true;
  setTimeout(() => (dragJustEnded = false)); // in case no click follows
  if (target !== null) {
    const ids = state.accounts.map((a) => a.id);
    ids.splice(ids.indexOf(id), 1);
    // Down, it goes after the target; up, before it: its place either way.
    const at = ids.indexOf(target) + (accountIndex(id) < accountIndex(target) ? 1 : 0);
    ids.splice(at, 0, id);
    setAccountOrder(ids).catch(showError);
  }
});

document.addEventListener("pointercancel", endDrag);
document.addEventListener("keydown", (event) => {
  if (navDrag?.moving && event.key === "Escape") {
    endDrag();
  }
});

$("mailbox-nav").addEventListener(
  "click",
  (event) => {
    if (dragJustEnded) {
      dragJustEnded = false;
      event.stopPropagation();
      event.preventDefault();
    }
  },
  true, // before the heading's own click
);

function accountIndex(id) {
  return state.accounts.findIndex((a) => a.id === id);
}

function endDrag() {
  navDrag = null;
  document.body.classList.remove("dragging-account");
  markDrag();
}

// markDrag shows which account is dragged, and a line where it would go:
// above the target's name when it goes up, below the target's last
// mailbox when it goes down.
function markDrag() {
  for (const node of $("mailbox-nav").querySelectorAll(".dragged, .drop-before, .drop-after")) {
    node.classList.remove("dragged", "drop-before", "drop-after");
  }
  if (!navDrag?.moving) {
    return;
  }
  const rows = (id) => [...$("mailbox-nav").querySelectorAll(`li[data-account="${id}"]`)];
  for (const row of rows(navDrag.id)) {
    row.classList.add("dragged");
  }
  if (navDrag.target !== null) {
    const target = rows(navDrag.target);
    if (accountIndex(navDrag.id) < accountIndex(navDrag.target)) {
      target.at(-1)?.classList.add("drop-after");
    } else {
      target[0]?.classList.add("drop-before");
    }
  }
}

// showTitles writes the counts where they show: the new mail in the inbox
// in the header and in the tab title, the shown mailbox above the list.
function showTitles() {
  const mb = state.mailbox;
  $("search-scope").hidden = state.search === null;
  for (const button of $("search-scope").querySelectorAll("button")) {
    button.setAttribute("aria-pressed", String(button.dataset.scope === state.searchIn));
  }
  if (state.search !== null) {
    $("list-title").replaceChildren(icon("search"), t("list.search"));
    $("list-unread").textContent =
      state.loaded > 0 ? t("list.found", { count: `${state.loaded}${state.nextCursor ? "+" : ""}` }) : "";
  } else {
    $("list-title").replaceChildren(
      mb ? mailboxIcon(mb) : "",
      mb ? mailboxLabel(mb) : "",
      mb && manyAccounts() ? el("span", { class: "list-account" }, accountLabel(mb.account)) : "",
    );
    $("list-unread").textContent = mb && showsUnread(mb) && mb.unread > 0 ? t("list.unread", { n: mb.unread }) : "";
  }
  // Empty Trash, Empty Spam: also with nothing stored, while the server may
  // still hold older messages there.
  const emptiable = state.search === null && ["trash", "junk"].includes(mb?.role);
  $("empty-mailbox").hidden = !emptiable || (mb.total === 0 && mb.history_complete);
  if (emptiable) {
    setLabel($("empty-mailbox"), "trash", t("list.empty", { mailbox: mailboxLabel(mb) }));
  }
  // A label: rename it, give it a colour, or delete it.
  $("edit-label").hidden = !(state.search === null && mb && !mb.role);
  setLabel($("edit-label"), "edit", t("label.edit"));
  // The inboxes, whichever mailbox is shown: that is where new mail
  // arrives. The tab shows the count too, so new mail is seen in a
  // background tab.
  const unread = newMail();
  $("new-count").replaceChildren(...newMailText(unread));
  document.title = unread > 0 ? t("title.unread", { n: unread }) : t("title.plain");
}

// newMailText says how many unread messages the inbox holds, with the
// number stressed: "You have <strong>3</strong> new emails".
function newMailText(n) {
  if (n === 0) {
    return [t("header.noNewMail")];
  }
  return tNodes("header.newMail", { n: el("strong", {}, String(n)) }, n);
}

// showMailbox makes mb the listed mailbox and loads its first page.
async function showMailbox(mb) {
  state.listGen += 1;
  state.search = null;
  $("search-input").value = "";
  state.mailbox = mb;
  state.listed = mb?.id ?? null; // which mailbox's list the page shows
  state.loaded = 0;
  state.nextCursor = null;
  state.endCursor = null;
  listData.clear();
  untickAll();
  $("empty").textContent = t("list.noMessages");
  updateServerSearch();
  $("messages").replaceChildren();
  $("list-pane").scrollTop = 0;
  showNav();
  showTitles();
  if (!mb) {
    $("empty").hidden = false;
    $("more").hidden = true;
    return;
  }
  await loadMore();
}

// A search looks for the words in the whole of a message (searchIn "all"),
// or only in who sent it ("from"): for someone who knows the sender but not
// what the mail said. The address says which: #/search/<words> or
// #/from/<words>.
function searchHash(q, searchIn) {
  return `#/${searchIn === "from" ? "from" : "search"}/${encodeURIComponent(q)}`;
}

// searchKey names a search with where it looks, for telling searches apart.
function searchKey(q = state.search, searchIn = state.searchIn) {
  return `${searchIn}:${q}`;
}

// searchQuery is the shown search as the API takes it. By sender, each word
// becomes from:word, found only in the sender's name and address; a phrase
// in quotes stays one; words with an operator of their own, such as
// is:unread, and -excluded words stay as typed.
function searchQuery() {
  if (state.searchIn !== "from") {
    return state.search;
  }
  return (state.search.match(/"[^"]*"?|\S+/g) ?? [])
    .map((word) => (word.includes(":") && !word.startsWith('"')) || word.startsWith("-") ? word : `from:${word}`)
    .join(" ");
}

// showSearch lists the messages of every account that match q, newest
// first, in place of a mailbox's list.
async function showSearch(q, searchIn = "all") {
  state.listGen += 1;
  state.search = q;
  state.searchIn = searchIn;
  state.mailbox = null;
  state.listed = searchKey(q, searchIn);
  state.loaded = 0;
  state.nextCursor = null;
  state.endCursor = null;
  listData.clear();
  untickAll();
  if (document.activeElement !== $("search-input")) {
    $("search-input").value = q; // also when the address was typed or came back
  }
  $("empty").textContent = t("list.nothingFound");
  $("empty").hidden = true;
  $("more").hidden = true;
  $("messages").replaceChildren();
  $("list-pane").scrollTop = 0;
  showNav(); // no mailbox is the selected one
  showTitles();
  await loadMore();
}

// loadMore appends the next page, continuing at the cursor the last one gave.
// It runs when the list nears its end (see the observer below) and from the
// Load more button; one page at a time.
async function loadMore() {
  const gen = state.listGen;
  if (state.loadingGen === gen || (!state.mailbox && state.search === null)) {
    return; // this list already has a page on its way
  }
  state.loadingGen = gen;
  try {
    const params = new URLSearchParams({ limit: "50" });
    if (state.nextCursor) {
      params.set("cursor", state.nextCursor);
    }
    if (state.mailbox?.view) {
      params.set(state.mailbox.view, "1");
    }
    let url = `/api/mailboxes/${state.mailbox && sourceOf(state.mailbox)}/messages?${params}`;
    if (state.search !== null) {
      params.set("q", searchQuery());
      url = `/api/search?${params}`;
    }
    const page = await api(url);
    if (gen !== state.listGen) {
      return; // the list was shown anew (another mailbox, a reload) meanwhile
    }
    for (const m of page.messages) {
      listData.set(m.id, m);
    }
    $("messages").append(...page.messages.map(messageItem));
    state.loaded += page.messages.length;
    state.nextCursor = page.next_cursor;
    state.endCursor = page.end_cursor ?? state.endCursor;
    $("empty").hidden = state.loaded > 0;
    updateMore();
    markOpen();
    if (state.search !== null) {
      showTitles(); // how many were found
    }
  } finally {
    if (state.loadingGen === gen) {
      state.loadingGen = null;
    }
    updateServerSearch();
  }
  // On a tall screen one page may not fill the list, and the observer only
  // reports changes: load on while the end is still in sight.
  if (gen === state.listGen && hasMore() && endIsNear()) {
    loadNext().catch(showError);
  }
}

// olderOnServer reports whether the list has reached the end of what is
// stored while the mail server still has older messages. The first sync
// stores only the newest 50 of each mailbox; the rest comes on demand.
function olderOnServer() {
  return state.nextCursor === null && Boolean(state.mailbox) && !state.mailbox.history_complete;
}

function hasMore() {
  return state.nextCursor !== null || olderOnServer();
}

// loadNext loads what comes after the list: the next stored page, or at the
// end of what is stored, older messages from the mail server.
function loadNext() {
  if (state.nextCursor) {
    return loadMore();
  }
  if (olderOnServer()) {
    return loadOlder();
  }
  return Promise.resolve();
}

// loadOlder asks the server to fetch the 50 messages before the oldest one
// stored from the mail server, then lists them from where the list ends.
// That takes a few seconds, so the button says what is going on.
async function loadOlder() {
  const gen = state.listGen;
  const mb = state.mailbox;
  if (state.olderGen === gen || !mb) {
    return; // already on its way
  }
  state.olderGen = gen;
  updateMore();
  let result;
  try {
    result = await send("POST", `/api/mailboxes/${sourceOf(mb)}/older`);
  } finally {
    if (state.olderGen === gen) {
      state.olderGen = null;
    }
    if (gen === state.listGen) {
      updateMore(); // also after an error: the button is there to try again
    }
  }
  if (result.complete) {
    mb.history_complete = true;
  }
  if (gen !== state.listGen) {
    return; // another mailbox is shown by now; the mail is stored anyway
  }
  if (result.stored > 0) {
    refreshCounts().catch(showError); // older unread mail changes the counts
  }
  if (result.stored === 0) {
    updateMore(); // nothing older was left; the button goes away
    return;
  }
  // Go on from the end of the list. With nothing listed yet, endCursor is
  // null and the list starts from the top.
  state.nextCursor = state.endCursor;
  await loadMore();
}

// updateMore shows the button at the end of the list as what comes next:
// the next stored page, older mail from the server, or nothing at all.
function updateMore() {
  const more = $("more");
  const fetching = state.olderGen !== null && state.olderGen === state.listGen;
  more.hidden = !hasMore();
  more.disabled = fetching;
  if (fetching) {
    more.textContent = t("list.fetchingOlder");
  } else if (olderOnServer()) {
    more.textContent = t("list.loadOlder");
  } else {
    more.textContent = t("list.loadMore");
  }
}

function endIsNear() {
  const pane = $("list-pane").getBoundingClientRect();
  return $("more").getBoundingClientRect().top < pane.bottom + 400;
}

// messageItem is one line of the list. It also accepts a whole message, which
// has every field a summary has.
function messageItem(m) {
  const subject = el("span", { class: "subject" });
  if (m.starred) {
    subject.append(el("span", { class: "star", title: t("list.starred") }, icon("star", "filled"), " "));
  }
  subject.append(...rowLabels(m));
  // A search result comes with the words searched for marked.
  subject.append(...(m.subject_marked?.length ? marked(m.subject_marked) : [m.subject || t("msg.noSubject")]));
  if (m.has_attachments) {
    subject.append(" ", el("span", { class: "clip", title: t("list.hasAttachments") }, icon("attach")));
  }
  // A search result also says where it is, and shows a piece of its text.
  const where = m.snippet
    ? el(
        "span",
        { class: "snippet" },
        el("span", { class: "where" }, whereLabel(m)),
        " ",
        ...marked(m.snippet),
      )
    : "";

  const picked = selected.has(m.id);
  const item = el(
    "li",
    { class: `item${m.seen ? "" : " unread"}${picked ? " picked" : ""}`, "data-testid": "message-row" },
    // Beside the link, not in it: a tick does not open the message.
    el("input", {
      type: "checkbox",
      class: "pick",
      checked: picked,
      ariaLabel: t("bulk.pick"),
      "data-testid": "message-select",
      onclick: (event) => pick(m.id, event.target.checked, event.shiftKey),
    }),
    el(
      "a",
      { href: `${listHash()}/message/${m.id}` },
      // Mail you sent shows whom it went to; your own name on every line
      // would say nothing.
      el("span", { class: "from" }, direction(m), m.outgoing ? recipientNames(m.to) : senderName(m.from), readMark(m)),
      el("span", { class: "date" }, shortDate(m.sent_at)),
      subject,
      where,
    ),
  );
  item.dataset.id = String(m.id);
  return item;
}

// rowLabels returns the chips of a line in the list, one for each label of
// the message but the label shown, as in the sidebar's order. A click on
// one opens that label instead of the message.
function rowLabels(m) {
  const shown = state.search === null ? state.mailbox?.id : null;
  const ids = (m.labels ?? []).filter((id) => id !== shown);
  const labels = sortMailboxes(state.mailboxes.filter((b) => ids.includes(b.id)));
  return labels.map((b) =>
    el(
      "span",
      {
        class: b.color ? `row-label label-${b.color}` : "row-label",
        title: t("labels.open", { name: b.name }),
        "data-testid": "message-row-label",
        onclick: (event) => {
          event.preventDefault(); // not the message's link around it
          event.stopPropagation();
          location.hash = `#/mailbox/${b.id}`;
        },
      },
      b.name,
    ),
  );
}

// redrawList draws the lines of the list again from what they were drawn
// from, after the labels were renamed or coloured.
function redrawList() {
  for (const [id, m] of listData) {
    listItem(id)?.replaceWith(messageItem(m));
  }
  markOpen();
}

// marked turns the pieces of a search result's text into text and <mark>s.
// Every piece goes in as text, never as HTML: it comes from a mail.
function marked(segments) {
  return segments.map((s) => (s.hit ? el("mark", {}, s.text) : s.text));
}

// whereLabel names the mailbox a search result is in, and its account when
// there is more than one: "Inbox · Work".
function whereLabel(m) {
  const label = mailboxLabel({ role: m.role, name: m.mailbox });
  return manyAccounts() ? t("list.where", { mailbox: label, account: accountLabel(m.account) }) : label;
}

// listData keeps what the list was drawn from, by id, so a line drawn again
// (after a change of its flags) keeps what only the list had, such as the
// marked words of a search.
const listData = new Map();

function listItem(id) {
  return $("messages").querySelector(`li[data-id="${Number(id)}"]`);
}

// markOpen highlights the open message in the list.
function markOpen() {
  for (const item of $("messages").children) {
    item.classList.toggle("open", item.dataset.id === String(state.openId));
  }
}

// --- The open message --------------------------------------------------------

async function openMessage(id) {
  state.openId = id;
  markOpen();
  document.body.classList.add("reading"); // phones: the message instead of the list

  const m = await api(`/api/messages/${id}`);
  if (state.openId !== id) {
    return; // another message was opened while this one loaded
  }
  showMessage(m);
  loadMoveTargets(m).catch((err) => {
    state.moveTargetsFor = null; // try again with the next message
    showError(err);
  });

  // Opening a message reads it, as in any mail client.
  if (!m.seen) {
    await busy(() => setFlags({ seen: true }));
  }
}

// showPane shows one of the reader's panes: "placeholder", "message" or
// "compose".
function showPane(name) {
  $("placeholder").hidden = name !== "placeholder";
  $("message").hidden = name !== "message";
  $("compose").hidden = name !== "compose";
}

function showMessage(m) {
  showPane("message");
  closeReply(); // an answer started for another message does not belong here
  $("subject").textContent = m.subject || t("msg.noSubject");
  $("headers").replaceChildren(...headerRows(m));
  showAttachments(m);
  showFlags(m);
  showMailboxActions(m);
  showMessageLabels(m.labels ?? []);
  showReceiptRequest(m);
  showInvitation(m);
  $("trackers").hidden = !m.trackers;
  if (m.trackers) {
    $("trackers").textContent = t("msg.trackers", { n: m.trackers });
  }

  const frame = $("html-body");
  const text = $("text-body");
  if (m.has_html) {
    frame.src = `/api/messages/${m.id}/html`;
    frame.hidden = false;
    text.hidden = true;
    $("images-bar").hidden = false;
  } else {
    frame.removeAttribute("src");
    frame.hidden = true;
    showText(text, m.text_body, m.quote);
    text.hidden = false;
    $("images-bar").hidden = true;
  }
  $("reader").scrollTop = 0;
}

// showText fills the text body. The old message under a reply (quote, from
// the server: its first line, and whether it starts open) folds behind a
// "•••" button, and lines quoted with ">" get a bar beside them, one per
// level.
function showText(box, body, quote) {
  const lines = body.split("\n");
  if (!quote) {
    box.replaceChildren(...quoted(lines));
    return;
  }
  const old = el("div", { class: "old-message", hidden: !quote.open }, ...quoted(lines.slice(quote.line)));
  const toggle = el("button", { type: "button", class: "quote-toggle", "data-testid": "quote-toggle", onclick: () => {
    old.hidden = !old.hidden;
    toggle.setAttribute("aria-expanded", String(!old.hidden));
    toggle.title = t(old.hidden ? "msg.showQuoted" : "msg.hideQuoted");
  } }, "•••");
  toggle.setAttribute("aria-expanded", String(quote.open));
  toggle.title = t(quote.open ? "msg.hideQuoted" : "msg.showQuoted");
  const above = lines.slice(0, quote.line);
  while (above.length > 0 && above[above.length - 1].trim() === "") {
    above.pop(); // the gap before the button is its margin
  }
  box.replaceChildren(...quoted(above), toggle, old);
}

// quoted turns lines into text and, for each run of lines starting with
// ">", a block with the bar, holding those lines with one ">" less.
function quoted(lines) {
  const nodes = [];
  let run = [];
  let inQuote = false;
  const flush = () => {
    if (run.length > 0) {
      nodes.push(inQuote ? el("div", { class: "text-quote" }, ...quoted(run)) : run.join("\n"));
    }
    run = [];
  };
  for (const line of lines) {
    const isQuote = /^\s*>/.test(line);
    if (isQuote !== inQuote) {
      flush();
      inQuote = isQuote;
    }
    run.push(isQuote ? line.replace(/^\s*> ?/, "") : line);
  }
  flush();
  return nodes;
}

// showReceiptRequest offers to send the read receipt the sender asks for.
function showReceiptRequest(m) {
  const ask = m.receipt?.ask;
  $("receipt-bar").hidden = !ask;
  if (ask) {
    $("receipt-text").textContent = t("receipt.ask", { address: ask });
  }
}

// answerReceipt sends the read receipt, or declines; either way the
// question goes away and does not come back for this message.
async function answerReceipt(sendIt) {
  const id = state.current.id;
  const buttons = [$("receipt-send"), $("receipt-decline")];
  buttons.forEach((b) => (b.disabled = true));
  try {
    await send("POST", `/api/messages/${id}/receipt`, { send: sendIt });
    $("receipt-bar").hidden = true;
    if (sendIt) {
      showNotice(t("receipt.sent"));
    }
  } catch (err) {
    showError(err);
  } finally {
    buttons.forEach((b) => (b.disabled = false));
  }
}

$("receipt-send").addEventListener("click", () => answerReceipt(true));
$("receipt-decline").addEventListener("click", () => answerReceipt(false));

// --- Invitations ----------------------------------------------------------------
//
// A mail may bring an event (iTIP): an invitation, a change or the end of
// one, or a guest's answer to the user's. The card above the text says what,
// and for an invitation has the user's answer on three buttons. The answer
// goes into the calendar, if the event is there, else by mail to the
// organizer; nothing goes anywhere unless the user clicks.

// showInvitation draws the card of the event the message brings, if any.
function showInvitation(m) {
  const inv = m.invitation;
  const box = $("invitation");
  box.hidden = !inv;
  if (!inv) {
    box.replaceChildren();
    return;
  }
  const e = readEvent({ ...inv, event: 0 });
  const cancelled = inv.cancelled || inv.method === "cancel";
  const canAnswer = ["request", ""].includes(inv.method) && !cancelled && inv.role === "guest";
  box.classList.toggle("cancelled", cancelled);
  box.replaceChildren(
    el("p", { class: "invitation-head", "data-testid": "invitation-status" }, icon("calendar"), invitationStatus(inv, cancelled)),
    el("h3", { class: "invitation-title", "data-testid": "invitation-title" }, inv.title || t("calendar.noTitle")),
    el("p", { "data-testid": "invitation-when" }, eventWhen(e)),
    inv.repeats ? el("p", { class: "muted" }, icon("sync"), repeatText(inv.repeat)) : "",
    inv.location ? el("p", {}, ...withLinks(inv.location)) : "",
    ...peopleOf(inv),
    inv.newer ? el("p", { class: "muted", "data-testid": "invitation-newer" }, t("invite.newer")) : "",
    el(
      "div",
      { class: "invitation-actions" },
      canAnswer ? answerButtons(inv.answer, (answer, buttons) => answerInvitation(m, answer, buttons)) : "",
      inv.event
        ? el("button", { type: "button", "data-testid": "invitation-show-button", onclick: () => showInCalendar(inv.event.id, e.first) }, icon("calendar"), t("invite.show"))
        : "",
    ),
  );
}

// invitationStatus says what the mail is: "Invitation", "Cancelled", "Ana
// accepted".
function invitationStatus(inv, cancelled) {
  if (cancelled) {
    return t("invite.cancelled");
  }
  if (inv.method === "reply") {
    const who = inv.guests[0];
    return who ? t(`invite.replied.${answerKey(who.answer)}`, { name: personName(who) }) : t("invite.event");
  }
  if (inv.method === "request") {
    return t(inv.role === "organizer" ? "invite.yours" : "invite.request");
  }
  return t("invite.event");
}

// answerKey is the key of the texts for an answer; one not known counts as
// none yet.
function answerKey(answer) {
  return ["accepted", "tentative", "declined", "delegated"].includes(answer) ? answer : "needs-action";
}

function personName(p) {
  return p.name || p.email;
}

// sameAddress compares addresses as Gmail does, which ignores dots and
// what comes after + (see calendar.SameAddress).
function sameAddress(a, b) {
  const norm = (address) => {
    let [local, domain] = (address ?? "").toLowerCase().split("@");
    if (/^(gmail|googlemail)\.com$/.test(domain)) {
      [local, domain] = [local.split("+")[0].replaceAll(".", ""), "gmail"];
    }
    return `${local}@${domain}`;
  };
  return Boolean(a && b) && norm(a) === norm(b);
}

// peopleOf is who invites and who is invited, with their answers: the
// organizer on a line, the guests folded under how many they are and what
// they said.
function peopleOf({ organizer, guests = [] }) {
  if (!organizer && guests.length === 0) {
    return [];
  }
  const people = guests.filter((p) => p.answer); // a room answers nothing
  const counts = ["accepted", "tentative", "declined", "needs-action"]
    .map((a) => [a, people.filter((p) => answerKey(p.answer) === a).length])
    .filter(([, n]) => n > 0)
    .map(([a, n]) => t(`invite.count.${a}`, { n }));
  return [
    organizer
      ? el("p", { "data-testid": "event-organizer", title: organizer.email }, icon("user"), t("invite.organizer", { name: personName(organizer) }))
      : "",
    people.length === 0
      ? ""
      : el(
          "details",
          { class: "guest-list" },
          el("summary", { "data-testid": "guest-count" }, icon("users"), [t("invite.guests", { n: people.length }), ...counts].join(" · ")),
          el(
            "ul",
            {},
            ...guests.map((p) =>
              el(
                "li",
                { title: p.email, "data-testid": "guest" },
                el("span", { class: "guest-name" }, personName(p)),
                sameAddress(p.email, organizer?.email) ? el("span", { class: "muted" }, t("invite.organizerTag")) : "",
                p.answer ? el("span", { class: `guest-answer answer-${answerKey(p.answer)}`, "data-testid": "guest-answer" }, t(`answer.${answerKey(p.answer)}`)) : "",
              ),
            ),
          ),
        ),
  ];
}

// answerButtons are Yes, Maybe and No, the user's answer pressed.
function answerButtons(current, onAnswer) {
  const buttons = ["accepted", "tentative", "declined"].map((a) =>
    el("button", { type: "button", ariaPressed: String(current === a), "data-testid": `answer-${a}-button`, onclick: () => onAnswer(a, buttons) }, t(`invite.${a}`)),
  );
  return el("p", { class: "invite-answer", role: "group", ariaLabel: t("invite.going"), "data-testid": "invite-answer" }, el("span", {}, t("invite.going")), ...buttons);
}

// answered tells where the answer went: into the calendar, which tells the
// organizer, or by mail.
function answered(res, organizer) {
  const name = organizer ? personName(organizer) : "";
  showNotice(t(res.sent === "mail" ? "invite.sentMail" : "invite.sentCalendar", { name }));
}

async function answerInvitation(m, answer, buttons) {
  buttons.forEach((b) => (b.disabled = true));
  try {
    answered(await send("POST", `/api/messages/${m.id}/invitation`, { answer }), m.invitation.organizer);
    m.invitation.answer = answer;
    if (state.current?.id === m.id) {
      showInvitation(m);
    }
    if (cal.open) {
      showCalendar(true).catch(showError);
    }
  } catch (err) {
    showError(err);
  } finally {
    buttons.forEach((b) => (b.disabled = false));
  }
}

// answerEvent answers an invitation from the calendar panel.
async function answerEvent(e, answer, buttons) {
  buttons.forEach((b) => (b.disabled = true));
  try {
    answered(await send("POST", `/api/calendar/events/${e.event}/answer`, { answer, version: e.version }), e.organizer);
  } catch (err) {
    showError(err);
  } finally {
    buttons.forEach((b) => (b.disabled = false));
  }
  await showCalendar(true).catch(showError);
}

// showInCalendar opens the panel at the day of an event, with the event
// open.
function showInCalendar(id, day) {
  Object.assign(cal, { view: "day", day, month: null, onlyDay: false, reveal: id });
  if (cal.open) {
    showCalendar(true).catch(showError);
  } else {
    if (phone.matches && !history.state?.calendar) {
      history.pushState({ calendar: true }, "");
    }
    setCalendar(true);
  }
}

// showFlags updates what depends on read and starred: the buttons, and the
// message's line in the list. The body is not reloaded.
function showFlags(m) {
  state.current = m;
  if (listData.has(m.id)) {
    // So that the line, drawn again later, shows what it shows now.
    listData.set(m.id, { ...listData.get(m.id), ...m });
  }
  // The sign of what the click makes it: a closed envelope for unread.
  setLabel($("toggle-seen"), m.seen ? "mail" : "mail-open", t(m.seen ? "msg.markUnread" : "msg.markRead"));
  setLabel($("toggle-star"), "star", t(m.starred ? "msg.unstar" : "msg.star"), m.starred ? "filled" : "");
  $("toggle-star").classList.toggle("starred", m.starred);

  const item = listItem(m.id);
  if (item) {
    item.replaceWith(messageItem(m));
    markOpen();
  }
}

function headerRows(m) {
  const rows = [
    [t("header.from"), fromValue(m)],
    [t("header.to"), m.to.map(addressText).join(", ")],
  ];
  if (m.cc.length > 0) {
    rows.push([t("header.cc"), m.cc.map(addressText).join(", ")]);
  }
  rows.push([t("header.date"), m.sent_at ? fullFormat.format(new Date(m.sent_at)) : t("msg.noDate")]);
  // Mail you sent asking for read receipts: who opened it and when, as
  // far as their mail programs said.
  const readBy = m.receipt?.read_by ?? [];
  if (readBy.length > 0) {
    rows.push([t("header.read"), readBy.map((r) => `${r.reader} · ${fullFormat.format(new Date(r.read_at))}`).join(", ")]);
  } else if (m.receipt?.requested) {
    rows.push([t("header.read"), t("receipt.waiting")]);
  }
  return rows.flatMap(([name, value]) => [el("dt", {}, name), el("dd", {}, value)]);
}

// fromValue is the sender, with a link to all the mail from that address:
// for when what they wrote about is forgotten, but not who it was. Next to
// it is a button that blocks them, or unblocks them if they are.
function fromValue(m) {
  const from = m.from;
  if (!from.email) {
    return addressText(from);
  }
  const link = el(
    "a",
    { class: "from-search", "data-testid": "sender-search-link", href: searchHash(from.email, "from"), onclick: () => rememberBeforeSearch() },
    icon("search"),
    t("msg.allFromSender"),
  );
  const parts = [addressText(from), " ", link];
  if (blocksOf(from.email).length > 0) {
    parts.push(" ", el("button", { type: "button", class: "from-search", "data-testid": "unblock-sender-button", onclick: () => unblockOpenSender().catch(showError) }, icon("block"), t("block.unblockSender")));
  } else if (junkOf(m.account) && !isOwnAddress(from.email)) {
    parts.push(" ", el("button", { type: "button", class: "from-search", "data-testid": "block-sender-button", onclick: () => openBlockDialog(m) }, icon("block"), t("block.sender")));
  }
  return el("span", {}, ...parts);
}

// showAttachments lists the real attachments as download links. Inline parts
// such as a logo are shown inside the HTML instead.
//
// A large attachment may still be on the mail server only: the sync leaves
// it there so mail arrives quickly. Its size is then an estimate, and the
// download starts as soon as the server sends the first bytes.
function showAttachments(m) {
  const files = m.attachments.filter((a) => !a.inline);
  $("attachments").replaceChildren(
    ...files.map((a) =>
      el(
        "li",
        { "data-testid": "attachment-item" },
        el("a", { href: `/api/messages/${m.id}/attachments/${a.index}`, download: "", "data-testid": "attachment-link" }, a.filename || t("attachment.unnamed")),
        " ",
        a.on_server
          ? el(
              "span",
              { class: "muted", title: t("attachment.onServerTitle") },
              t("attachment.onServer", { size: formatSize(a.size) }),
            )
          : el("span", { class: "muted" }, formatSize(a.size)),
      ),
    ),
  );
  $("attachments").hidden = files.length === 0;
}

function closeMessage() {
  state.openId = null;
  state.current = null;
  markOpen();
  document.body.classList.remove("reading");
  showPane("placeholder");
  $("html-body").removeAttribute("src");
}

// --- Changing the open message -------------------------------------------------

// busy runs a change while the toolbar is disabled, so a double click cannot
// send it twice, and shows the error if it fails. Every change goes to the
// mail server first, which takes about a second.
async function busy(change) {
  // Back stays usable: leaving does not interfere with the change.
  const controls = document.querySelectorAll(".toolbar button:not(.back), .toolbar select");
  for (const c of controls) {
    c.disabled = true;
  }
  clearError();
  try {
    await change();
  } catch (err) {
    showError(err);
  } finally {
    for (const c of controls) {
      c.disabled = false;
    }
  }
}

// setFlags changes read or starred, e.g. setFlags({ starred: true }).
//
// It is optimistic: the page shows the change at once, as if it had already
// worked, and the request follows. The API answers with the message as the
// server now has it, which replaces the guess; if the request fails, the
// change is undone and the error shown. Almost every change works, so the
// page feels instant instead of waiting for the mail server.
async function setFlags(flags) {
  const before = state.current;
  const id = before.id;
  applyFlags(id, { ...before, ...flags }); // the guess: the old message with the new flags

  let m;
  try {
    m = await send("PATCH", `/api/messages/${id}`, flags);
  } catch (err) {
    applyFlags(id, before); // undo
    throw err;
  }
  applyFlags(id, m);
  await refreshCounts();
}

// applyFlags shows message m's flags on the toolbar if it is still open, and
// on its line in the list.
function applyFlags(id, m) {
  if (state.openId === id) {
    showFlags(m);
  } else {
    listItem(id)?.replaceWith(messageItem({ ...listData.get(id), ...m }));
  }
}

// moveAway moves the open message out of the list, with move doing the
// request; it answers where the message went.
// The notice says where it went, or notice if given.
async function moveAway(move, notice) {
  const id = state.current.id;
  const result = await move(id);
  leaveList(id);
  showNotice(notice ?? t("notice.moved", { mailbox: result.mailbox }));
  location.hash = listHash();
  await refreshCounts();
}

// leaveList takes a message that left the shown mailbox out of the list.
function leaveList(id) {
  // The cursor of the next page stays valid: it names a place in the list
  // (a date and an id), not a position, so a gap before it does not matter.
  if (listItem(id)) {
    listItem(id).remove();
    state.loaded -= 1;
  }
  $("empty").hidden = state.loaded > 0;
}

// emptyMailbox deletes every message of the shown Trash or Spam for good,
// on the mail server too, after asking: nothing brings them back.
async function emptyMailbox() {
  const mb = state.mailbox;
  const label = mailboxLabel(mb);
  const sure = await ask({
    title: t("list.empty", { mailbox: label }),
    text: t("confirm.empty", { mailbox: label }),
    ok: t("list.empty", { mailbox: label }),
    okIcon: "trash",
    danger: true,
  });
  if (!sure) {
    return;
  }
  $("empty-mailbox").disabled = true;
  try {
    const { deleted } = await send("POST", `/api/mailboxes/${mb.id}/empty`);
    showNotice(t("notice.emptied", { mailbox: label, n: deleted }));
    location.hash = listHash();
    await reloadList();
  } finally {
    $("empty-mailbox").disabled = false;
  }
}

$("empty-mailbox").addEventListener("click", () => {
  emptyMailbox().catch(showError);
});

// mailboxOf returns the stored mailbox a message is in, and junkOf the spam
// mailbox of an account; undefined if there is none.
function mailboxOf(m) {
  return state.mailboxes.find((b) => b.id === m.mailbox_id);
}

function junkOf(account) {
  return state.mailboxes.find((b) => b.account === account && b.role === "junk");
}

// canArchive reports whether a message can be archived: whether it is in
// the inbox. The server finds where to (Archive, or All Mail with Gmail),
// and makes Archive if there is neither.
function canArchive(role) {
  return role === "inbox";
}

// inTrashOrSpam reports whether a message is where Delete deletes for good.
function inTrashOrSpam(m) {
  return ["trash", "junk"].includes(mailboxOf(m)?.role);
}

// showMailboxActions sets the buttons that depend on where the message is:
// in Trash and Spam Delete deletes for good, in Spam Not spam takes it back
// to the inbox, and elsewhere Spam moves it to the spam mailbox.
function showMailboxActions(m) {
  const role = mailboxOf(m)?.role;
  setLabel($("delete"), "trash", t(inTrashOrSpam(m) ? "msg.deleteForever" : "msg.delete"));
  $("archive").hidden = !canArchive(role);
  $("not-spam").hidden = role !== "junk";
  $("report-spam").hidden = role === "junk" || role === "trash" || !junkOf(m.account);
}

// loadMoveTargets fills the "Move to" list with the mailboxes on the server
// of the open message's account that can hold messages, except the one it
// is in. The next message from the same mailbox uses the list again.
async function loadMoveTargets(m) {
  const key = `${m.account}/${m.mailbox_id}`;
  if (state.moveTargetsFor === key) {
    return;
  }
  state.moveTargetsFor = key;
  $("move-to").replaceChildren(el("option", { value: "" }, t("msg.moveTo")));
  const here = state.mailboxes.find((b) => b.id === m.mailbox_id)?.name;
  const { mailboxes } = await api(`/api/server/mailboxes?account=${m.account}`);
  if (state.moveTargetsFor !== key) {
    return; // a message of another mailbox was opened meanwhile
  }
  const targets = mailboxes.filter((b) => b.selectable && b.name !== here);
  $("move-to").append(...targets.map((b) => el("option", { value: b.name }, b.name)));
}

$("toggle-seen").addEventListener("click", () => {
  busy(() => setFlags({ seen: !state.current.seen }));
});
$("toggle-star").addEventListener("click", () => {
  busy(() => setFlags({ starred: !state.current.starred }));
});
$("delete").addEventListener("click", async () => {
  if (inTrashOrSpam(state.current)) {
    // For good: nothing can bring it back, so ask.
    const sure = await ask({
      title: t("msg.deleteForever"),
      text: t("confirm.deleteForever"),
      ok: t("msg.deleteForever"),
      okIcon: "trash",
      danger: true,
    });
    if (!sure) {
      return;
    }
    busy(() => moveAway((id) => send("DELETE", `/api/messages/${id}?forever=1`), t("notice.deletedForever")));
    return;
  }
  // No question first: Delete moves to Trash, from where the mail can be
  // taken back.
  busy(() => moveAway((id) => send("DELETE", `/api/messages/${id}`)));
});
// Archive: out of the inbox, into Archive or, with Gmail, All Mail.
$("archive").addEventListener("click", () => {
  busy(() => moveAway((id) => send("POST", `/api/messages/${id}/archive`), t("notice.archived")));
});
// Not spam: back to the inbox, which also teaches the server's spam filter.
$("not-spam").addEventListener("click", async () => {
  if (!(await unblockForInbox([state.current]).catch(failed))) {
    return;
  }
  busy(() => moveAway((id) => send("POST", `/api/messages/${id}/move`, { mailbox: "INBOX" }), t("notice.notSpam")));
});
$("report-spam").addEventListener("click", () => {
  const junk = junkOf(state.current.account);
  if (junk) {
    busy(() => moveAway((id) => send("POST", `/api/messages/${id}/move`, { mailbox: junk.name }), t("notice.spam")));
  }
});
$("move-to").addEventListener("change", async () => {
  const dest = $("move-to").value;
  $("move-to").value = "";
  if (dest && (dest !== "INBOX" || (await unblockForInbox([state.current]).catch(failed)))) {
    busy(() => moveAway((id) => send("POST", `/api/messages/${id}/move`, { mailbox: dest })));
  }
});

// --- Blocked senders ---------------------------------------------------------------
//
// Mail from a blocked sender goes to Spam as it comes into the inbox. The
// server does that, after each sync; here are the button next to the
// sender, the dialog it opens, and the list behind Blocked senders in the
// menu. An entry is an address, or a domain with all the domains below it.

async function loadBlocked() {
  const { blocked } = await api("/api/blocked");
  state.blocked = blocked;
}

// blocksOf returns the entries that block an address, as block.Matches on
// the server decides it.
function blocksOf(email) {
  const addr = email.toLowerCase();
  return state.blocked.filter(({ sender }) => (sender.includes("@") ? addr === sender : addr.endsWith(`@${sender}`) || addr.endsWith(`.${sender}`)));
}

function isOwnAddress(email) {
  return state.accounts.some((a) => a.email.toLowerCase() === email.toLowerCase());
}

// failed shows why something did not work, and answers false: it was not done.
function failed(err) {
  showError(err);
  return false;
}

// drawSender draws the header of the open message again, after its sender
// was blocked or unblocked.
function drawSender() {
  if (state.openId !== null && state.current?.id === state.openId) {
    $("headers").replaceChildren(...headerRows(state.current));
  }
}

async function unblock(entries) {
  for (const b of entries) {
    try {
      await send("DELETE", `/api/blocked/${b.id}`);
    } catch (err) {
      if (err.body?.code !== "not_blocked") {
        throw err; // else another tab did it
      }
    }
    state.blocked = state.blocked.filter((x) => x.id !== b.id);
  }
  drawSender();
}

async function unblockOpenSender() {
  const entries = blocksOf(state.current.from.email);
  await unblock(entries);
  showNotice(t("block.unblocked", { sender: entries.map((b) => b.sender).join(", ") }));
}

// unblockForInbox is asked before messages go back to the inbox: those of a
// blocked sender would not stay there, so it offers to unblock them. It
// answers whether to go on.
async function unblockForInbox(messages) {
  const entries = [...new Set(messages.flatMap((m) => blocksOf(m.from.email)))];
  if (entries.length === 0) {
    return true;
  }
  const sure = await ask({
    title: t("block.unblockSender"),
    text: t("block.backToSpam", { sender: entries.map((b) => b.sender).join(", ") }),
    ok: t("block.unblockAndMove"),
    okIcon: "inbox",
  });
  if (sure) {
    await unblock(entries);
  }
  return sure;
}

let blocking = null; // the message whose sender the block dialog is about

function openBlockDialog(m) {
  blocking = m;
  $("block-form").reset();
  $("block-text").textContent = t("block.text", { sender: m.from.email });
  $("block-choice").hidden = !m.sender_domain;
  $("block-domain-text").textContent = t("block.wholeDomain", { domain: m.sender_domain ?? "" });
  $("block-error").hidden = true;
  $("block-dialog").showModal();
}

$("block-cancel").addEventListener("click", () => $("block-dialog").close());
$("block-dialog-close").addEventListener("click", () => $("block-dialog").close());

$("block-form").addEventListener("submit", async (event) => {
  event.preventDefault();
  const m = blocking;
  const sender = $("block-domain").checked && m.sender_domain ? m.sender_domain : m.from.email;
  const move = $("block-move").checked;
  $("block-error").hidden = true;
  $("block-fields").disabled = true;
  let result;
  try {
    result = await send("POST", "/api/blocked", { sender, move });
  } catch (err) {
    $("block-error").textContent = err.message;
    $("block-error").hidden = false;
    return;
  } finally {
    $("block-fields").disabled = false;
  }
  $("block-dialog").close();
  showNotice(result.moved > 0 ? t("block.blockedMoved", { sender: result.sender, n: result.moved }) : t("block.blocked", { sender: result.sender }));
  if (result.failed > 0) {
    showError(new Error(t("block.notMoved", { n: result.failed })));
  }
  try {
    await loadBlocked();
    drawSender();
    if (result.moved > 0) {
      await leaveBlocked(m);
    }
  } catch (err) {
    showError(err);
  }
});

// leaveBlocked brings the page up to date after a blocked sender's mail
// went from the inbox to Spam, message m perhaps with it.
async function leaveBlocked(m) {
  if (state.openId === m.id && mailboxOf(m)?.role === "inbox") {
    leaveList(m.id);
    location.hash = listHash();
  }
  if (state.mailbox?.role === "inbox" && state.search === null && state.page === null) {
    await reloadList();
  } else {
    await refreshCounts();
  }
}

// drawBlocked fills the list, in alphabetical order as the server sends it.
function drawBlocked() {
  $("blocked-list").replaceChildren(
    ...state.blocked.map((b) =>
      el(
        "li",
        { "data-testid": "blocked-item" },
        el("div", { class: "account-info" }, el("span", {}, b.sender), el("span", { class: "muted" }, t("block.since", { date: dayFormat.format(new Date(b.created_at)) }))),
        el("button", { type: "button", "data-testid": "blocked-unblock-button", ariaLabel: t("block.unblockOne", { sender: b.sender }), onclick: (event) => unblockListed(b, event.currentTarget) }, t("block.unblock")),
      ),
    ),
  );
  $("blocked-none").hidden = state.blocked.length > 0;
}

function blockedError(text) {
  $("blocked-error").textContent = text;
  $("blocked-error").hidden = !text;
}

async function unblockListed(b, button) {
  blockedError("");
  button.disabled = true;
  try {
    await unblock([b]);
    drawBlocked();
    $("blocked-sender").focus(); // the button that had it is gone
  } catch (err) {
    button.disabled = false;
    blockedError(err.message);
  }
}

$("blocked-senders").addEventListener("click", async () => {
  closeUserMenu();
  $("blocked-form").reset();
  blockedError("");
  drawBlocked();
  $("blocked-dialog").showModal();
  try {
    await loadBlocked(); // another tab may have changed it
    drawBlocked();
  } catch (err) {
    blockedError(err.message);
  }
});
$("blocked-dialog-close").addEventListener("click", () => $("blocked-dialog").close());

$("blocked-form").addEventListener("submit", async (event) => {
  event.preventDefault();
  blockedError("");
  $("blocked-add").disabled = true;
  try {
    await send("POST", "/api/blocked", { sender: $("blocked-sender").value, move: false });
    $("blocked-form").reset();
    await loadBlocked();
    drawBlocked();
    drawSender();
  } catch (err) {
    blockedError(err.message);
  } finally {
    $("blocked-add").disabled = false;
    $("blocked-sender").focus();
  }
});

// --- Labels ----------------------------------------------------------------------
//
// A label is a mailbox of one's own, without a role: with Gmail a label,
// with other servers a folder. It is made, renamed and deleted on the mail
// server; only its colour is kept here. One dialog does all of it.

let labelEdit = null; // { account, mailbox } while the dialog is open; mailbox null for a new one

// drawSwatches puts the colours in the dialog, as radio buttons drawn as
// dots, with their names in the reader's language; color is checked.
function drawSwatches(color) {
  $("label-swatches").replaceChildren(
    ...labelColors.map((c) => {
      const name = t(`label.colors.${c || "none"}`);
      return el(
        "label",
        { class: "color-choice", title: name },
        el("input", { type: "radio", name: "label-color", value: c, checked: c === color, ariaLabel: name, "data-testid": "label-color-option" }),
        el("span", { class: c ? `color-dot label-${c}` : "color-dot color-none" }),
      );
    }),
  );
}

// openLabelDialog opens the dialog for a new label of the account, or with
// mailbox for that label. A new label is opened once made, unless onCreated
// is given: then that is called with it instead.
function openLabelDialog(account, mailbox = null, onCreated = null) {
  labelEdit = { account, mailbox, onCreated };
  $("label-form").reset();
  $("label-dialog-title").textContent = mailbox ? t("label.editTitle") : t("label.newTitle");
  $("label-name").value = mailbox?.name ?? "";
  drawSwatches(mailbox?.color ?? "");
  $("label-delete").hidden = !mailbox;
  $("label-error").hidden = true;
  $("label-dialog").showModal();
  $("label-name").select();
}

function closeLabelDialog() {
  $("label-dialog").close();
}

$("label-cancel").addEventListener("click", closeLabelDialog);
$("label-dialog-close").addEventListener("click", closeLabelDialog);
$("label-dialog").addEventListener("close", () => {
  labelEdit = null; // also after Escape
});
$("edit-label").addEventListener("click", () => {
  if (state.mailbox && !state.mailbox.role) {
    openLabelDialog(state.mailbox.account, state.mailbox);
  }
});

function labelError(text) {
  $("label-error").textContent = text;
  $("label-error").hidden = false;
}

$("label-form").addEventListener("submit", async (event) => {
  event.preventDefault();
  if (!labelEdit) {
    return;
  }
  const { account, mailbox, onCreated } = labelEdit;
  const name = $("label-name").value.trim();
  const color = $("label-swatches").querySelector("input:checked")?.value ?? "";
  // Only what changed: a colour alone does not bother the mail server.
  const body = {};
  if (!mailbox || name !== mailbox.name) {
    body.name = name;
  }
  if (!mailbox || color !== mailbox.color) {
    body.color = color;
  }
  if (Object.keys(body).length === 0) {
    closeLabelDialog();
    return;
  }
  $("label-error").hidden = true;
  $("label-fields").disabled = true;
  let saved;
  try {
    saved = mailbox
      ? await send("PATCH", `/api/mailboxes/${mailbox.id}`, body)
      : await send("POST", `/api/mailboxes?account=${account}`, body);
  } catch (err) {
    labelError(err.message);
    $("label-name").select();
    return;
  } finally {
    $("label-fields").disabled = false;
  }
  closeLabelDialog();
  forgetMoveTargets(); // a new or renamed label is somewhere to move to
  await loadMailboxes().catch(showError);
  redrawList(); // its new name and colour on the lines of the list
  if (mailbox) {
    showNotice(t("label.saved", { name: saved.name }));
  } else if (onCreated) {
    await onCreated(saved);
  } else {
    showNotice(t("label.created", { name: saved.name }));
    location.hash = `#/mailbox/${saved.id}`;
  }
});

$("label-delete").addEventListener("click", async () => {
  const mailbox = labelEdit?.mailbox;
  if (!mailbox) {
    return;
  }
  closeLabelDialog();
  const sure = await ask({
    title: t("label.deleteTitle", { name: mailbox.name }),
    text: t("label.deleteText"),
    ok: t("label.delete"),
    okIcon: "trash",
    danger: true,
  });
  if (!sure) {
    return;
  }
  try {
    await send("DELETE", `/api/mailboxes/${mailbox.id}`);
  } catch (err) {
    showError(err);
    return;
  }
  showNotice(t("label.deleted", { name: mailbox.name }));
  forgetMoveTargets();
  if (state.mailbox?.id === mailbox.id) {
    location.hash = "#/";
  }
  await loadMailboxes().catch(showError);
  redrawList(); // a deleted label is no more on any line
});

// --- Labels of the open message ---------------------------------------------------
//
// A message has a label when it is also in that label's mailbox, so giving
// it one copies it there on the mail server, and taking one away deletes
// that copy. With Gmail it stays one message all the while.

// forgetMoveTargets makes the Move to lists ask the server again.
function forgetMoveTargets() {
  state.moveTargetsFor = null;
  state.bulkTargetsFor = null;
  if (state.current) {
    loadMoveTargets(state.current).catch(showError);
  }
}

// labelsOf returns the labels of an account, sorted as in the sidebar.
function labelsOf(account) {
  return sortMailboxes(state.mailboxes.filter((b) => b.account === account && !b.role));
}

// showMessageLabels shows the labels of the open message under its subject,
// ids of its account's labels.
function showMessageLabels(ids) {
  if (state.current) {
    state.current.labels = ids;
  }
  const labels = labelsOf(state.current?.account).filter((b) => ids.includes(b.id));
  $("message-labels").replaceChildren(...labels.map(labelChip));
  $("message-labels").hidden = labels.length === 0;
}

function labelChip(b) {
  const remove = t("labels.remove", { name: b.name });
  return el(
    "li",
    { class: b.color ? `label-chip label-${b.color}` : "label-chip", "data-testid": "message-label" },
    el("a", { href: `#/mailbox/${b.id}`, "data-testid": "message-label-link" }, labelIcon(b), b.name),
    el("button", { type: "button", class: "chip-remove", title: remove, ariaLabel: remove, "data-testid": "message-label-remove-button", onclick: () => busy(() => changeLabels([], [b.id])) }, "×"),
  );
}

// changeLabels gives the open message the labels add and takes away those
// in remove. If it was opened in a label it lost, it leaves the list.
async function changeLabels(add, remove) {
  const id = state.current.id;
  const result = await send("PATCH", `/api/messages/${id}/labels`, { add, remove });
  showNotice(t("labels.saved"));
  if (result.gone) {
    leaveList(id);
    if (state.openId === id) {
      location.hash = listHash();
    }
  } else if (state.openId === id) {
    showMessageLabels(result.labels);
    showFlags(state.current); // its line in the list, with the labels
  }
  await refreshCounts();
}

// labelsFor is what the labels dialog is open for: the open message, or
// the ticked ones ({ ids, account }) of the list.
let labelsFor = null;

// openLabelsDialog shows every label of the open message's account, those
// it has ticked. For several messages, ids, a label all of them have is
// ticked, and one only some have shows a dash: left so, it stays as it is
// on each.
function openLabelsDialog(ids = null) {
  const m = state.current;
  let messages = [m];
  let account = m?.account;
  if (ids) {
    messages = ids.map((id) => listData.get(id)).filter(Boolean);
    account = rowAccount(messages[0] ?? {});
  }
  if (!account || messages.length === 0) {
    return;
  }
  labelsFor = ids ? { ids, account } : { message: m.id, account };
  const labels = labelsOf(account);
  $("labels-choices").replaceChildren(
    ...labels.map((b) => {
      const having = messages.filter((x) => x.labels?.includes(b.id)).length;
      const start = having === 0 ? "off" : having === messages.length ? "on" : "some";
      const box = el("input", { type: "checkbox", value: String(b.id), checked: start === "on", indeterminate: start === "some", "data-testid": "labels-choice" });
      box.dataset.start = start;
      return el("li", {}, el("label", { class: "label-choice" }, box, labelIcon(b), el("span", {}, b.name)));
    }),
  );
  $("labels-none").hidden = labels.length > 0;
  $("labels-error").hidden = true;
  $("labels-dialog").showModal();
}

function closeLabelsDialog() {
  $("labels-dialog").close();
}

$("labels-button").addEventListener("click", () => openLabelsDialog());
$("labels-cancel").addEventListener("click", closeLabelsDialog);
$("labels-dialog-close").addEventListener("click", closeLabelsDialog);

// New label: made in the label dialog, then given to the message, or to
// all the ticked ones.
$("labels-new").addEventListener("click", () => {
  const target = labelsFor;
  if (!target) {
    return;
  }
  closeLabelsDialog();
  openLabelDialog(target.account, null, (saved) => {
    if (target.ids) {
      return bulkBusy(() => bulk("labels", target.ids, { add: [saved.id], remove: [] }));
    }
    if (state.current?.id === target.message) {
      return busy(() => changeLabels([saved.id], []));
    }
  });
});

$("labels-form").addEventListener("submit", async (event) => {
  event.preventDefault();
  const target = labelsFor;
  if (!target || (!target.ids && state.current?.id !== target.message)) {
    closeLabelsDialog();
    return;
  }
  // What changed from how each box started; a dash left alone changes nothing.
  const boxes = [...$("labels-choices").querySelectorAll("input")];
  const add = boxes.filter((b) => b.checked && b.dataset.start !== "on").map((b) => Number(b.value));
  const remove = boxes.filter((b) => !b.checked && !b.indeterminate && b.dataset.start !== "off").map((b) => Number(b.value));
  if (add.length + remove.length === 0) {
    closeLabelsDialog();
    return;
  }
  $("labels-error").hidden = true;
  $("labels-fields").disabled = true;
  try {
    if (target.ids) {
      await bulkBusy(() => bulk("labels", target.ids, { add, remove }), true);
    } else {
      await changeLabels(add, remove);
    }
  } catch (err) {
    $("labels-error").textContent = err.message;
    $("labels-error").hidden = false;
    return;
  } finally {
    $("labels-fields").disabled = false;
  }
  closeLabelsDialog();
});

$("labels-dialog").addEventListener("close", () => {
  labelsFor = null; // also after Escape
});

// --- Several messages at once --------------------------------------------------
//
// Each line of the list has a tick box. While any is ticked, a bar takes
// the place of the list's head, with what can be done to them all: one
// request, POST /api/messages/batch, and one command per mailbox to the
// mail server. A message that cannot be changed does not stop the others.

const selected = new Set(); // ids of the ticked lines
let lastPicked = null; // the line ticked last, where Shift+click starts from

// rowAccount and rowRole say whose a listed message is and what kind of
// mailbox it is in: a search result says so itself, a mailbox's line is in
// the mailbox shown.
function rowAccount(m) {
  return state.search === null ? state.mailbox?.account : m.account;
}

function rowRole(m) {
  return (state.search === null ? state.mailbox?.role : m.role) ?? "";
}

function listedIds() {
  return [...$("messages").children].map((item) => Number(item.dataset.id));
}

// pick ticks or unticks a line; with Shift, also every line between it and
// the one ticked before, as in a file manager.
function pick(id, on, range) {
  let ids = [id];
  if (range && lastPicked !== null && lastPicked !== id) {
    const listed = listedIds();
    const from = listed.indexOf(lastPicked);
    const to = listed.indexOf(id);
    if (from >= 0 && to >= 0) {
      ids = listed.slice(Math.min(from, to), Math.max(from, to) + 1);
    }
  }
  for (const x of ids) {
    if (on) {
      selected.add(x);
    } else {
      selected.delete(x);
    }
  }
  lastPicked = id;
  drawBulk();
}

function untickAll() {
  selected.clear();
  lastPicked = null;
  drawBulk();
}

function tickedMessages() {
  return [...selected].map((id) => listData.get(id)).filter(Boolean);
}

// drawBulk shows the ticks on the lines, and the bar with what it would do
// to the ticked messages: Mark read unless all are read, Star unless all
// are starred, Delete for good when all are in Trash or Spam.
function drawBulk() {
  for (const id of selected) {
    if (!listData.has(id)) {
      selected.delete(id); // left the list
    }
  }
  for (const item of $("messages").children) {
    const on = selected.has(Number(item.dataset.id));
    item.classList.toggle("picked", on);
    const box = item.querySelector(".pick");
    if (box) {
      box.checked = on;
    }
  }
  const n = selected.size;
  document.body.classList.toggle("picking", n > 0);
  $("bulk-bar").hidden = n === 0;
  $("list-head").hidden = n > 0;
  if (n === 0) {
    return;
  }
  const all = listedIds().length;
  $("select-all").checked = n === all;
  $("select-all").indeterminate = n < all;
  $("bulk-count").textContent = t("bulk.count", { n });

  const ms = tickedMessages();
  const allSeen = ms.every((m) => m.seen);
  const allStarred = ms.every((m) => m.starred);
  bulkButton("bulk-seen", allSeen ? "mail" : "mail-open", t(allSeen ? "msg.markUnread" : "msg.markRead"));
  bulkButton("bulk-star", "star", t(allStarred ? "msg.unstar" : "msg.star"), allStarred ? "filled" : "");

  // Labels and mailboxes belong to an account: for one account only.
  const accounts = new Set(ms.map(rowAccount));
  const account = accounts.size === 1 ? [...accounts][0] : null;
  $("bulk-labels").hidden = account === null;
  $("bulk-move-wrap").hidden = account === null;
  if (account !== null) {
    loadBulkTargets(account).catch((err) => {
      state.bulkTargetsFor = null;
      showError(err);
    });
  }

  $("bulk-archive").hidden = !ms.some((m) => canArchive(rowRole(m)));
  bulkButton("bulk-archive", "archive", t("msg.archive"));
  const roles = ms.map(rowRole);
  const forever = roles.every((r) => r === "trash" || r === "junk");
  bulkButton("bulk-delete", "trash", t(forever ? "msg.deleteForever" : "msg.delete"));
  const allSpam = roles.every((r) => r === "junk");
  const spammable = ms.filter((m) => !["junk", "trash"].includes(rowRole(m)) && junkOf(rowAccount(m)));
  $("bulk-spam").hidden = !allSpam && spammable.length === 0;
  bulkButton("bulk-spam", "spam", t(allSpam ? "msg.notSpam" : "msg.spam"));
}

// bulkButton sets a button of the bar: an icon, its name in the tooltip.
function bulkButton(id, iconName, text, iconClass = "") {
  const button = $(id);
  button.replaceChildren(icon(iconName, iconClass));
  button.title = text;
  button.ariaLabel = text;
}

// loadBulkTargets fills the bar's "Move to" with the mailboxes of the
// account on the server, except the one shown.
async function loadBulkTargets(account) {
  const here = state.search === null ? state.mailbox?.name : null;
  const key = `${account}/${here}`;
  if (state.bulkTargetsFor === key) {
    return;
  }
  state.bulkTargetsFor = key;
  $("bulk-move").replaceChildren(el("option", { value: "" }, t("msg.moveTo")));
  const { mailboxes } = await api(`/api/server/mailboxes?account=${account}`);
  if (state.bulkTargetsFor !== key) {
    return;
  }
  const targets = mailboxes.filter((b) => b.selectable && b.name !== here);
  $("bulk-move").append(...targets.map((b) => el("option", { value: b.name }, b.name)));
}

// bulkBusy runs a change of the ticked messages with the bar disabled, as
// busy does for the open message. With rethrow the caller shows the error.
async function bulkBusy(change, rethrow = false) {
  const controls = $("bulk-bar").querySelectorAll("button, select, input");
  for (const c of controls) {
    c.disabled = true;
  }
  clearError();
  try {
    await change();
  } catch (err) {
    if (rethrow) {
      throw err;
    }
    showError(err);
  } finally {
    for (const c of controls) {
      c.disabled = false;
    }
  }
}

// What each action does to a message's line, if it stays in the list.
const bulkFlags = {
  read: { seen: true },
  unread: { seen: false },
  star: { starred: true },
  unstar: { starred: false },
};

// bulk does action to the messages ids and shows what came of it: lines
// that left the mailbox go, the others are drawn anew and stay ticked, for
// what comes next. Those that failed stay too, with the reason the first
// one failed.
async function bulk(action, ids, extra = {}) {
  if (ids.length === 0) {
    return;
  }
  const result = await send("POST", "/api/messages/batch", { ids, action, ...extra });
  const leaves = ["move", "archive", "delete", "delete_forever", "spam"].includes(action);
  let leftOpen = false;
  for (const d of result.done) {
    if (leaves || d.gone) {
      selected.delete(d.id);
      leftOpen ||= state.openId === d.id;
      leaveList(d.id);
      listData.delete(d.id);
      continue;
    }
    const change = action === "labels" ? { labels: d.labels } : bulkFlags[action];
    if (state.openId === d.id && state.current) {
      if (change.labels) {
        showMessageLabels(change.labels);
      }
      showFlags({ ...state.current, ...change });
    } else if (listData.has(d.id)) {
      const m = { ...listData.get(d.id), ...change };
      listData.set(d.id, m);
      listItem(d.id)?.replaceWith(messageItem(m));
    }
  }
  drawBulk();
  if (leftOpen) {
    location.hash = listHash();
  }

  const done = result.done.length;
  if (done > 0) {
    showNotice(bulkNotice(action, extra, done));
  }
  if (result.failed.length > 0) {
    const first = result.failed[0];
    const reason = hasText(`error.${first.code}`) ? t(`error.${first.code}`) : first.error;
    showError(new Error(t("bulk.failed", { n: result.failed.length, error: reason })));
  }
  await refreshCounts();
}

// bulkNotice says what was done to how many.
function bulkNotice(action, extra, n) {
  switch (action) {
    case "move":
      return extra.mailbox === "INBOX" ? t("bulk.notSpam", { n }) : t("bulk.moved", { n, mailbox: extra.mailbox });
    case "delete":
      return t("bulk.deleted", { n });
    case "delete_forever":
      return t("bulk.deletedForever", { n });
    case "spam":
      return t("bulk.spam", { n });
    case "archive":
      return t("bulk.archived", { n });
    default:
      return t("bulk.changed", { n });
  }
}

$("select-all").addEventListener("click", () => {
  // Ticks every line loaded so far; with all ticked, unticks them.
  const all = listedIds();
  if (selected.size === all.length) {
    untickAll();
    return;
  }
  for (const id of all) {
    selected.add(id);
  }
  drawBulk();
});
$("bulk-clear").addEventListener("click", untickAll);
$("bulk-seen").addEventListener("click", () => {
  const ms = tickedMessages();
  bulkBusy(() => bulk(ms.every((m) => m.seen) ? "unread" : "read", ms.map((m) => m.id)));
});
$("bulk-star").addEventListener("click", () => {
  const ms = tickedMessages();
  bulkBusy(() => bulk(ms.every((m) => m.starred) ? "unstar" : "star", ms.map((m) => m.id)));
});
$("bulk-labels").addEventListener("click", () => openLabelsDialog([...selected]));
$("bulk-move").addEventListener("change", async () => {
  const dest = $("bulk-move").value;
  $("bulk-move").value = "";
  const ids = [...selected];
  if (dest && (dest !== "INBOX" || (await unblockForInbox(tickedMessages()).catch(failed)))) {
    bulkBusy(() => bulk("move", ids, { mailbox: dest }));
  }
});
$("bulk-delete").addEventListener("click", async () => {
  const ms = tickedMessages();
  if (ms.every((m) => ["trash", "junk"].includes(rowRole(m)))) {
    const sure = await ask({
      title: t("msg.deleteForever"),
      text: t("bulk.confirmForever", { n: ms.length }),
      ok: t("msg.deleteForever"),
      okIcon: "trash",
      danger: true,
    });
    if (sure) {
      bulkBusy(() => bulk("delete_forever", ms.map((m) => m.id)));
    }
    return;
  }
  // To Trash, from where they can be taken back; those already there stay.
  bulkBusy(() => bulk("delete", ms.filter((m) => rowRole(m) !== "trash").map((m) => m.id)));
});
// Only those in the inbox; the others stay ticked.
$("bulk-archive").addEventListener("click", () => {
  const ids = tickedMessages()
    .filter((m) => canArchive(rowRole(m)))
    .map((m) => m.id);
  bulkBusy(() => bulk("archive", ids));
});
$("bulk-spam").addEventListener("click", async () => {
  const ms = tickedMessages();
  if (ms.every((m) => rowRole(m) === "junk")) {
    if (!(await unblockForInbox(ms).catch(failed))) {
      return;
    }
    bulkBusy(() => bulk("move", ms.map((m) => m.id), { mailbox: "INBOX" }));
    return;
  }
  const ids = ms.filter((m) => !["junk", "trash"].includes(rowRole(m)) && junkOf(rowAccount(m))).map((m) => m.id);
  bulkBusy(() => bulk("spam", ids));
});
// Escape unticks everything, unless it is for something else: a field, a
// dialog, the search box.
document.addEventListener("keydown", (event) => {
  const typing = ["INPUT", "TEXTAREA", "SELECT"].includes(document.activeElement?.tagName) && !document.activeElement.classList.contains("pick");
  if (event.key === "Escape" && selected.size > 0 && !typing && !document.querySelector("dialog[open]")) {
    untickAll();
  }
});

// --- Writing -------------------------------------------------------------------

// showCompose shows the form for a new message (#/compose). Its fields keep
// what was typed while other mail is read, until the message is sent.
function showCompose() {
  state.openId = null;
  state.current = null;
  markOpen();
  document.body.classList.add("reading"); // phones: the form instead of the list
  $("html-body").removeAttribute("src");
  showPane("compose");
  if (!$("compose-to").value) {
    // A new message goes out from the account whose mail is shown.
    $("compose-from").value = String(state.mailbox?.account ?? state.accounts[0]?.id);
    $("compose-to").focus();
  }
}

// openReply shows the answer form for the open message. The server decides
// who the answer goes to (Reply-To or the sender, plus the other recipients
// for Reply all); this line only says roughly whom.
function openReply(all) {
  const m = state.current;
  state.replyAll = all;
  $("reply-to").textContent = all
    ? t("reply.toAll", { name: senderName(m.from) })
    : t("reply.to", { address: addressText(m.from) });
  $("reply").hidden = false;
  $("reply-body").focus();
}

function closeReply() {
  $("reply").reset(); // empties the text
  $("reply").hidden = true;
}

// sending disables a form while its message is on the way, so it cannot go
// out twice, then confirms whom it went to, or shows why it did not go.
// It reports whether the message was sent.
async function sending(form, request) {
  const fieldset = form.querySelector("fieldset"); // disabling it disables every field and button in it
  const button = form.querySelector('button[type="submit"]');
  fieldset.disabled = true;
  setLabel(button, "send", t("send.sending")); // with large files that can take a while
  clearError();
  try {
    const sent = await request();
    const to = [...sent.to, ...sent.cc, ...(sent.bcc ?? [])].map((a) => a.email).join(", ");
    const n = sent.attachments?.length ?? 0;
    showNotice(n === 0 ? t("notice.sent", { to }) : t("notice.sentFiles", { to, n }));
    if (sent.not_saved) {
      // It went out; only the copy for Sent is missing, and sending again
      // would send it twice. A warning, not an error: going back to the
      // list, as comes next, takes errors away.
      toast(t("send.notSaved"), "warning", errorTime);
    }
    return true;
  } catch (err) {
    showError(err);
    return false;
  } finally {
    fieldset.disabled = false;
    setLabel(button, "send", t("send.send"));
  }
}

// --- Files to send ------------------------------------------------------------

// The files chosen in each form that sends mail, by the form's id. They are
// File objects, the browser's handles on files the user picked: nothing is
// read until the message is sent.
const chosenFiles = { compose: [], reply: [] };

// At most this much can be sent together: what the server takes, as Gmail.
const maxFilesSize = 25 * 1024 * 1024;

// addFiles adds files to a form, leaving out any that would make them too
// large together.
function addFiles(formId, files) {
  const list = chosenFiles[formId];
  for (const file of files) {
    const total = list.reduce((sum, f) => sum + f.size, 0) + file.size;
    if (total > maxFilesSize) {
      showError(new Error(t("files.tooLarge", { name: file.name })));
      continue;
    }
    list.push(file);
  }
  showFiles(formId);
}

// showFiles lists a form's files, each with its size and a button that
// takes it away again.
function showFiles(formId) {
  const list = chosenFiles[formId];
  const remove = (file) => () => {
    list.splice(list.indexOf(file), 1);
    showFiles(formId);
  };
  $(`${formId}-files`).replaceChildren(
    ...list.map((file) =>
      el(
        "li",
        { "data-testid": "file-item" },
        el("span", {}, file.name),
        el("span", { class: "muted" }, formatSize(file.size)),
        el("button", { type: "button", class: "remove-file", "data-testid": "file-remove-button", title: t("files.remove", { name: file.name }), ariaLabel: t("files.remove", { name: file.name }), onclick: remove(file) }, "×"),
      ),
    ),
  );
  $(`${formId}-files`).hidden = list.length === 0;
  if (formId === "reply") {
    $("reply-body").required = list.length === 0; // a file alone can be the answer
  }
}

// base64 reads a file and returns its content in base64, the way JSON
// carries bytes.
function base64(file) {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => {
      // A data URL: "data:application/pdf;base64," and then the content.
      const url = reader.result;
      const comma = url.indexOf(",");
      resolve(comma < 0 ? "" : url.slice(comma + 1));
    };
    reader.onerror = () => reject(new Error(t("files.unreadable", { name: file.name, reason: reader.error?.message })));
    reader.readAsDataURL(file);
  });
}

// filesJSON reads a form's files, for the request that sends them.
function filesJSON(formId) {
  return Promise.all(
    chosenFiles[formId].map(async (file) => ({
      filename: file.name,
      content_type: file.type, // "" if the browser does not know it
      data: await base64(file),
    })),
  );
}

for (const form of [$("compose"), $("reply")]) {
  const input = $(`${form.id}-file-input`);
  $(`${form.id}-attach`).addEventListener("click", () => input.click());
  input.addEventListener("change", () => {
    addFiles(form.id, input.files);
    input.value = ""; // so that the same file can be chosen again
  });

  // Emptying a form (sent, Cancel, logged out) forgets its files too.
  form.addEventListener("reset", () => {
    chosenFiles[form.id].length = 0;
    showFiles(form.id);
  });

  // Files dragged from the desktop can be dropped anywhere on the form.
  form.addEventListener("dragover", (event) => {
    if (event.dataTransfer.types.includes("Files")) {
      event.preventDefault(); // this says "dropping here is fine"
      form.classList.add("dropping");
    }
  });
  form.addEventListener("dragleave", (event) => {
    if (!form.contains(event.relatedTarget)) {
      form.classList.remove("dropping");
    }
  });
  form.addEventListener("drop", (event) => {
    form.classList.remove("dropping");
    if (event.dataTransfer.files.length > 0) {
      event.preventDefault();
      addFiles(form.id, event.dataTransfer.files);
    }
  });
}

// A file dropped anywhere else would make the browser open it in place of
// the app, and what was typed would be lost.
window.addEventListener("dragover", (event) => {
  if (!event.defaultPrevented && event.dataTransfer.types.includes("Files")) {
    event.preventDefault();
    event.dataTransfer.dropEffect = "none"; // the pointer says "not here"
  }
});
window.addEventListener("drop", (event) => {
  if (!event.defaultPrevented && event.dataTransfer.types.includes("Files")) {
    event.preventDefault();
  }
});

// The forms are never submitted by the browser itself (that would load a
// new page). preventDefault stops that, and the handler sends the fields as
// JSON instead.
$("compose").addEventListener("submit", async (event) => {
  event.preventDefault();
  const sent = await sending($("compose"), async () =>
    send("POST", "/api/send", {
      account: Number($("compose-from").value) || 0,
      to: $("compose-to").value,
      cc: $("compose-cc").value,
      bcc: $("compose-bcc").value,
      subject: $("compose-subject").value,
      body: $("compose-body").value,
      attachments: await filesJSON("compose"),
      read_receipt: $("compose-receipt").checked,
    }),
  );
  if (sent) {
    $("compose").reset();
    location.hash = listHash();
  }
});

$("reply").addEventListener("submit", async (event) => {
  event.preventDefault();
  const id = state.current.id;
  const sent = await sending($("reply"), async () =>
    send("POST", `/api/messages/${id}/reply`, {
      body: $("reply-body").value,
      all: state.replyAll,
      attachments: await filesJSON("reply"),
      read_receipt: $("reply-receipt").checked,
    }),
  );
  if (sent) {
    closeReply();
  }
});

$("reply-button").addEventListener("click", () => openReply(false));
$("reply-all-button").addEventListener("click", () => openReply(true));
$("reply-cancel").addEventListener("click", closeReply);

for (const form of [$("compose"), $("reply")]) {
  form.addEventListener("keydown", (event) => {
    if (event.key !== "Enter") {
      return;
    }
    if (event.ctrlKey || event.metaKey) {
      // Ctrl+Enter (Cmd+Enter on a Mac) sends. requestSubmit runs the
      // browser's checks (required fields) first, then the submit handler.
      event.preventDefault();
      form.requestSubmit();
    } else if (event.target.tagName === "INPUT") {
      // A plain Enter in a one-line field would submit the form: a browser
      // rule for forms, and here it would send a half-written mail.
      event.preventDefault();
    }
  });
}

// --- Sync ----------------------------------------------------------------------

// startSync asks the server to sync every account, then follows the syncs
// until they are done.
async function startSync() {
  clearError();
  // The syncs are done when as many "sync" events have come as were asked
  // for. Counted before asking, so an event that comes back quickly is not
  // missed.
  const from = syncEvents;
  let target = from;
  const ids = state.accounts.map((a) => a.id);
  for (const id of ids) {
    target += 1;
    try {
      await send("POST", `/api/sync?account=${id}`);
    } catch (err) {
      if (err.status !== 409) {
        throw err;
      }
      // One is running already. The server runs one more right after it
      // for this click; its event is the second one.
      target += 1;
    }
  }
  await followSync(from, target, ids);
}

// followSync shows that syncs run until syncEvents reaches target, see
// waitForSync, and then what they brought.
async function followSync(from, target, ids) {
  for (const button of syncButtons) {
    button.disabled = true;
    button.classList.add("running");
  }
  $("sync-status").textContent = t("sync.syncing");
  syncLine.running = true;
  drawSyncLine();
  try {
    const done = await waitForSync(from, target, ids);
    if (done.failed.length > 0) {
      $("sync-status").textContent = "";
      // The event only says that it failed; the reason is in the server's log.
      const failed = done.failed[0];
      throw new Error(manyAccounts() ? t("status.failedOf", { account: accountLabel(failed) }) : t("status.failed"));
    }
    $("sync-status").textContent = done.new === 0 ? t("sync.upToDate") : t("sync.new", { n: done.new });
    // Over the event stream every mailbox that changed has been reloaded
    // already ("mailbox" events). Found by asking, those events were missed.
    if (done.asked) {
      await reloadList();
    }
  } finally {
    for (const button of syncButtons) {
      button.disabled = false;
      button.classList.remove("running");
    }
    syncLine.running = false;
    // Also when the events were missed and the syncs were found by asking.
    await refreshSyncLine().catch(() => drawSyncLine());
  }
}

// --- The status line at the bottom ------------------------------------------
//
// It says when the mail was last synced: "Synced 3 min ago", with a tick,
// or a spinning arrow while a sync runs, or a warning when the last one
// failed. With several accounts it takes the oldest of their last syncs:
// all mail is at least that fresh. The server's "sync" events bring the
// news; GET /api/sync fills it in after loading and after asking for a sync.
const syncLine = {
  finished: new Map(), // account id → when its last sync finished (ms)
  failed: new Set(), // accounts whose last sync failed
  running: false, // a sync asked for here runs
};

// noteSyncStatus takes what GET /api/sync said about an account.
function noteSyncStatus(account, status) {
  if (status.finished_at) {
    syncLine.finished.set(account, Date.parse(status.finished_at));
  }
  if (status.error) {
    syncLine.failed.add(account);
  } else {
    syncLine.failed.delete(account);
  }
}

// refreshSyncLine asks every account how its last sync went.
async function refreshSyncLine() {
  const ids = state.accounts.map((a) => a.id);
  const statuses = await Promise.all(ids.map((id) => api(`/api/sync?account=${id}`)));
  ids.forEach((id, i) => noteSyncStatus(id, statuses[i]));
  drawSyncLine();
  return statuses;
}

function drawSyncLine() {
  const bar = $("status-bar");
  const ids = state.accounts.map((a) => a.id);
  bar.className = "status-bar";
  bar.title = "";
  if (ids.length === 0) {
    bar.replaceChildren(); // nothing to sync: the line hides
    return;
  }
  if (syncLine.running) {
    bar.classList.add("running");
    bar.replaceChildren(icon("sync"), t("sync.syncing"));
    return;
  }
  const failed = ids.find((id) => syncLine.failed.has(id));
  if (failed !== undefined) {
    bar.classList.add("failed");
    const text = manyAccounts() ? t("status.failedOf", { account: accountLabel(failed) }) : t("status.failed");
    bar.replaceChildren(icon("alert"), text);
    return;
  }
  const times = ids.map((id) => syncLine.finished.get(id)).filter((t) => t !== undefined);
  if (times.length === 0) {
    bar.replaceChildren(icon("sync"), t("status.notYet"));
    return;
  }
  const at = new Date(Math.min(...times));
  bar.classList.add("ok");
  bar.title = t("status.lastSynced", { time: fullFormat.format(at) });
  bar.replaceChildren(icon("check"), t("status.synced", { when: syncedAgo(at) }));
}

// syncedAgo says how long ago a sync was: "just now", "3 min ago", "at
// 14:05" the same day, "on 26 Nov 2026" before.
function syncedAgo(at) {
  const minutes = Math.floor((Date.now() - at) / 60000);
  if (minutes < 1) {
    return t("ago.justNow");
  }
  if (minutes < 60) {
    return t("ago.minutes", { n: minutes });
  }
  return at.toDateString() === new Date().toDateString()
    ? t("ago.at", { time: timeFormat.format(at) })
    : t("ago.on", { date: dayFormat.format(at) });
}

// The line says "min ago", so it is drawn anew every half minute.
setInterval(() => {
  if (!state.signedOut) {
    drawSyncLine();
  }
}, 30_000);

// --- The calendar --------------------------------------------------------------
//
// A panel that slides in from the right, beside the mail (over it on a
// phone), opened by the button next to New message and by the clock. At its
// top the days of a month to choose from; below them what takes place: on
// the chosen day, or in the 7 or 30 days from it on. Year shows the
// twelve months at once, and then one month or one day of it. The server
// has the events, copied from the account's own calendar, one entry for
// every repeat.

const cal = {
  open: false,
  view: "days7", // what the list shows: "day", "days7", "days30" or "year"
  day: startOfDay(new Date()), // the chosen day; its month or year is the one shown
  month: null, // in a year: the one month shown, 0 to 11, or null for them all
  onlyDay: false, // in a month of a year: only the chosen day
  from: null, // the events loaded are of the days from here...
  to: null, // ...up to here, not included
  calendars: [], // as /api/calendars lists them
  events: [], // as readEvent makes them
  byDay: new Map(), // day key -> its events, without those of hidden calendars
  hidden: new Set(readSetting("hiddenCalendars", [])), // ids of calendars
  gen: 0, // counts showCalendar calls; an answer to an older one is dropped
  drawnOn: "", // the day it was when the panel was drawn, for the mark on today
  reveal: 0, // the id of an event to show open once, as Show in calendar asks
};

const calMonthFormat = new Intl.DateTimeFormat(dateLocale(), { month: "long", year: "numeric" });
const calMonthName = new Intl.DateTimeFormat(dateLocale(), { month: "long" });
const calMonthShort = new Intl.DateTimeFormat(dateLocale(), { month: "short" });
const calWeekday = new Intl.DateTimeFormat(dateLocale(), { weekday: "short" });
const calWeekdayLong = new Intl.DateTimeFormat(dateLocale(), { weekday: "long" });
const calWeekdayNarrow = new Intl.DateTimeFormat(dateLocale(), { weekday: "narrow" });
const calDayFormat = new Intl.DateTimeFormat(dateLocale(), { weekday: "long", day: "numeric", month: "long" });
const calFullFormat = new Intl.DateTimeFormat(dateLocale(), { weekday: "long", day: "numeric", month: "long", year: "numeric" });
const calRangeFormat = new Intl.DateTimeFormat(dateLocale(), { day: "numeric", month: "short", year: "numeric" });

// Where the panel covers the mail; app.css has the same width.
const phone = matchMedia("(max-width: 800px)");

// readSetting returns what saveSetting kept in this browser, or otherwise.
function readSetting(name, otherwise) {
  try {
    const value = JSON.parse(localStorage.getItem(name));
    return typeof value === typeof otherwise && Array.isArray(value) === Array.isArray(otherwise) ? value : otherwise;
  } catch {
    return otherwise; // storage blocked, or not what was written
  }
}

function saveSetting(name, value) {
  try {
    localStorage.setItem(name, JSON.stringify(value));
  } catch {
    // Storage blocked: it lasts until the page is closed.
  }
}

// Days are Dates at midnight here, and written "2026-12-24" as keys and for
// the server. Adding goes through the calendar, not by 24 hours: the day
// the clocks change has 23 or 25.
function startOfDay(date) {
  return new Date(date.getFullYear(), date.getMonth(), date.getDate());
}

function addDays(day, n) {
  return new Date(day.getFullYear(), day.getMonth(), day.getDate() + n);
}

function twoDigits(n) {
  return String(n).padStart(2, "0");
}

function dayKey(day) {
  return `${day.getFullYear()}-${twoDigits(day.getMonth() + 1)}-${twoDigits(day.getDate())}`;
}

function dayOfKey(key) {
  const [year, month, day] = key.split("-").map(Number);
  return new Date(year, month - 1, day);
}

// Weeks begin on Monday in every language, like the clock's 24 hours.
function startOfWeek(day) {
  return addDays(day, -((day.getDay() + 6) % 7));
}

// clockTime writes a time as the clock does, "09:30".
function clockTime(date) {
  return `${twoDigits(date.getHours())}:${twoDigits(date.getMinutes())}`;
}

// calendarSpan is the days the list shows: from the first up to the second,
// which is not included.
function calendarSpan() {
  const year = cal.day.getFullYear();
  if (cal.view === "day" || (cal.view === "year" && cal.month !== null && cal.onlyDay)) {
    return [cal.day, addDays(cal.day, 1)];
  }
  if (cal.view === "days7") {
    return [cal.day, addDays(cal.day, 7)];
  }
  if (cal.view === "days30") {
    return [cal.day, addDays(cal.day, 30)];
  }
  return cal.month === null
    ? [new Date(year, 0, 1), new Date(year + 1, 0, 1)]
    : [new Date(year, cal.month, 1), new Date(year, cal.month + 1, 1)];
}

// calendarNeeds is the days there must be events for: the list's, and those
// of the six weeks the days to choose from take, or of the whole year.
function calendarNeeds() {
  const year = cal.day.getFullYear();
  const oneMonth = cal.view !== "year";
  const first = startOfWeek(new Date(year, oneMonth ? cal.day.getMonth() : 0, 1));
  const last = addDays(startOfWeek(new Date(year, oneMonth ? cal.day.getMonth() : 11, 1)), 42);
  const [from, to] = calendarSpan();
  return [from < first ? from : first, to > last ? to : last];
}

// showCalendar draws the panel as cal says, with events from the server
// unless it has them: going from month to month inside a year does not ask
// again. fresh asks in any case.
async function showCalendar(fresh = false, focus = null) {
  const gen = ++cal.gen;
  const [from, to] = calendarNeeds();
  if (fresh || cal.from === null || from < cal.from || to > cal.to) {
    $("calendar").classList.add("loading");
    try {
      const query = new URLSearchParams({ from: dayKey(from), to: dayKey(to), tz: timeZone });
      const [list, found] = await Promise.all([api("/api/calendars"), api(`/api/calendar/events?${query}`)]);
      if (gen !== cal.gen) {
        return;
      }
      Object.assign(cal, { from, to, calendars: list.calendars, events: found.events.map(readEvent) });
      sortByDay();
    } finally {
      if (gen === cal.gen) {
        $("calendar").classList.remove("loading");
      }
    }
  }
  $("calendar").classList.remove("loading"); // of a call this one overtook
  drawCalendar(focus);
}

// readEvent adds to an event of the API its moments as Dates, and the first
// and the last day it takes.
function readEvent(e) {
  const start = e.all_day ? dayOfKey(e.start) : new Date(e.start);
  const end = e.all_day ? dayOfKey(e.end) : new Date(e.end);
  const first = startOfDay(start);
  // One that ends at midnight does not take the day that begins then.
  const last = startOfDay(new Date(Math.max(first, end - 1)));
  return { ...e, key: `${e.event}-${e.start}`, start, end, first, last };
}

// sortByDay puts the events under each day they take, of those loaded.
function sortByDay() {
  cal.byDay = new Map();
  for (const e of cal.events) {
    if (cal.hidden.has(e.calendar)) {
      continue;
    }
    for (let day = e.first < cal.from ? cal.from : e.first; day <= e.last && day < cal.to; day = addDays(day, 1)) {
      const key = dayKey(day);
      if (!cal.byDay.has(key)) {
        cal.byDay.set(key, []);
      }
      cal.byDay.get(key).push(e);
    }
  }
}

function eventsOn(day) {
  return cal.byDay.get(dayKey(day)) ?? [];
}

// eventsIn returns the events of the days from up to to, each once.
function eventsIn(from, to) {
  const found = new Set();
  for (let day = from; day < to; day = addDays(day, 1)) {
    for (const e of eventsOn(day)) {
      found.add(e);
    }
  }
  return found;
}

// calendarColor gives an element the colour of an event's calendar, which
// app.css uses as --calendar.
function calendarColor(node, id) {
  const color = cal.calendars.find((c) => c.id === id)?.color;
  if (color) {
    node.style.setProperty("--calendar", color);
  }
  return node;
}

// drawCalendar draws the whole panel anew. What had the focus gets it back,
// or what focus names (a data-key), and opened events stay open.
function drawCalendar(focus = null) {
  const panel = $("calendar");
  const focused = focus ?? (panel.contains(document.activeElement) ? document.activeElement.dataset.key : null);
  const opened = new Set([...panel.querySelectorAll("details[open]")].map((d) => d.dataset.event));
  const year = cal.day.getFullYear();
  const wholeYear = cal.view === "year" && cal.month === null;
  cal.drawnOn = dayKey(new Date());

  $("calendar-view").querySelector(`input[value="${cal.view}"]`).checked = true;
  $("calendar-title").textContent = cal.view === "year" ? String(year) : calMonthFormat.format(cal.day);

  $("calendar-months").hidden = cal.view !== "year";
  $("calendar-months").replaceChildren(
    ...(cal.view !== "year" ? [] : Array.from({ length: 12 }, (_, month) => {
      const on = cal.month === month;
      return el("button", { type: "button", ariaPressed: String(on), "data-key": `month-${month}`, "data-testid": "calendar-month-button", onclick: () => pickMonth(on ? null : month) }, calMonthShort.format(new Date(year, month, 1)));
    })),
  );

  panel.classList.toggle("whole-year", wholeYear);
  $("calendar-grid").className = wholeYear ? "calendar-year" : "";
  $("calendar-grid").replaceChildren(
    ...(wholeYear ? Array.from({ length: 12 }, (_, month) => smallMonth(year, month)) : [monthGrid(year, cal.month ?? cal.day.getMonth(), false)]),
  );

  $("event-new").hidden = writableCalendars().length === 0;
  $("calendar-list").hidden = cal.calendars.length < 2;
  $("calendar-list").replaceChildren(
    ...cal.calendars.map((c) => {
      const account = state.accounts.find((a) => a.id === c.account);
      return calendarColor(
        el(
          "button",
          { type: "button", title: account?.email ?? "", ariaPressed: String(!cal.hidden.has(c.id)), "data-key": `calendar-${c.id}`, "data-testid": "calendar-toggle", onclick: () => toggleCalendar(c.id) },
          el("span", { class: "calendar-dot" }),
          c.name,
        ),
        c.id,
      );
    }),
  );

  drawCalendarEvents(opened, wholeYear);
  if (focused) {
    panel.querySelector(`[data-key="${CSS.escape(focused)}"]`)?.focus({ preventScroll: true });
  }
}

// monthGrid is the days of a month, in weeks. The days of other months that
// fill its first and last week are paler, or in a small one left out.
function monthGrid(year, month, small) {
  const first = new Date(year, month, 1);
  const start = startOfWeek(first);
  const daysBefore = (first.getDay() + 6) % 7;
  const daysInMonth = new Date(year, month + 1, 0).getDate();
  // Always six weeks, so that the list below does not jump from month to
  // month; a small one only those it needs.
  const cells = small ? daysBefore + daysInMonth : 42;
  const [from, to] = calendarSpan();
  const today = dayKey(new Date());
  // The whole of what the list shows is marked, where that is not all.
  const marks = cal.view !== "year" || cal.onlyDay;

  const grid = el("div", { class: small ? "calendar-grid small" : "calendar-grid" });
  for (let i = 0; i < 7; i++) {
    const day = addDays(start, i);
    grid.append(el("span", { class: "calendar-weekday", ariaHidden: "true" }, (small ? calWeekdayNarrow : calWeekday).format(day)));
  }
  for (let i = 0; i < cells; i++) {
    const day = addDays(start, i);
    const key = dayKey(day);
    const outside = day.getMonth() !== month;
    if (small && outside) {
      grid.append(el("span"));
      continue;
    }
    const events = eventsOn(day);
    const chosen = !small && marks && key === dayKey(cal.day);
    const classes = ["calendar-day"];
    for (const [name, on] of Object.entries({
      outside,
      weekend: i % 7 > 4,
      today: key === today,
      chosen,
      shown: !small && marks && day >= from && day < to,
      busy: events.length > 0,
    })) {
      if (on) {
        classes.push(name);
      }
    }
    const button = el(
      "button",
      {
        class: classes.join(" "),
        type: "button",
        // The Tab key stops at one day only; the arrows go to the others.
        tabIndex: !small && key === dayKey(cal.day) ? 0 : -1,
        ariaLabel: t("calendar.dayLabel", { date: calFullFormat.format(day), n: events.length }),
        "data-day": key,
        "data-key": `day-${key}`,
        "data-testid": "calendar-day",
      },
      String(day.getDate()),
    );
    if (key === today) {
      button.ariaCurrent = "date";
    }
    if (chosen) {
      button.ariaPressed = "true";
    }
    if (!small) {
      // A dot for each calendar with something on that day, three at most.
      const ids = [...new Set(events.map((e) => e.calendar))].slice(0, 3);
      button.append(el("span", { class: "calendar-dots" }, ...ids.map((id) => calendarColor(el("span", { class: "calendar-dot" }), id))));
    }
    grid.append(button);
  }
  return grid;
}

// smallMonth is one of the twelve of a year: its name, how much is in it,
// and its days.
function smallMonth(year, month) {
  const n = eventsIn(new Date(year, month, 1), new Date(year, month + 1, 1)).size;
  return el(
    "section",
    {},
    el(
      "button",
      { class: "calendar-month", type: "button", "data-key": `small-month-${month}`, "data-testid": "calendar-small-month", onclick: () => pickMonth(month) },
      el("strong", {}, calMonthName.format(new Date(year, month, 1))),
      n > 0 ? el("span", { class: "muted", ariaLabel: t("calendar.count", { n }) }, String(n)) : "",
    ),
    monthGrid(year, month, true),
  );
}

// drawCalendarEvents writes what the list shows, day by day. A whole year
// is too much to read: it says how much there is and asks for a month.
function drawCalendarEvents(opened, wholeYear) {
  const [from, to] = calendarSpan();
  const n = eventsIn(from, to).size;
  const oneDay = dayKey(addDays(from, 1)) === dayKey(to);
  let title = oneDay ? calFullFormat.format(from) : calRangeFormat.formatRange(from, addDays(to, -1));
  if (cal.view === "year" && !oneDay) {
    title = wholeYear ? t("calendar.wholeYear") : calMonthName.format(from); // the year is above
  }
  $("calendar-range").textContent = title;
  $("calendar-count").textContent = n > 0 ? t("calendar.count", { n }) : "";
  $("calendar-all").hidden = cal.view !== "year" || wholeYear;
  setLabel($("calendar-all"), "x", t(cal.onlyDay ? "calendar.wholeMonth" : "calendar.wholeYear"));

  const box = $("calendar-events");
  if (cal.calendars.length === 0) {
    box.replaceChildren(el("p", { class: "muted" }, t("calendar.noCalendars")));
    return;
  }
  if (n === 0) {
    box.replaceChildren(el("p", { class: "muted" }, t("calendar.noEvents")));
    return;
  }
  if (wholeYear) {
    box.replaceChildren(el("p", { class: "muted" }, t("calendar.pickMonth")));
    return;
  }
  const days = [];
  for (let day = from; day < to; day = addDays(day, 1)) {
    const events = eventsOn(day);
    if (events.length === 0) {
      continue;
    }
    const heading = dayKey(day) === cal.drawnOn ? `${t("calendar.today")} · ${calDayFormat.format(day)}` : calDayFormat.format(day);
    days.push(
      el(
        "section",
        { "data-testid": "calendar-events-day" },
        oneDay ? "" : el("h4", {}, heading),
        ...events.map((e) => eventItem(e, day, opened)),
      ),
    );
  }
  box.replaceChildren(...days);
  if (cal.reveal) {
    box.querySelector("details[open]")?.scrollIntoView({ block: "nearest" });
    cal.reveal = 0;
  }
}

// eventItem is an event on one of its days: when, what and where. A click
// opens the rest of it.
function eventItem(e, day, opened) {
  const key = `${e.key}-${dayKey(day)}`; // one that takes several days is there on each
  const name = cal.calendars.find((c) => c.id === e.calendar)?.name ?? "";
  const about = plainText(e.description);
  const item = el(
    "details",
    { class: "calendar-event", open: opened.has(key) || e.event === cal.reveal, "data-event": key, "data-testid": "calendar-event" },
    el(
      "summary",
      { "data-key": `event-${key}` },
      el("span", { class: "calendar-time" }, eventTime(e, day)),
      el(
        "span",
        { class: "calendar-what" },
        el("strong", {}, e.title || t("calendar.noTitle")),
        e.repeats ? el("span", { class: "muted", title: t("calendar.repeats") }, icon("sync")) : "",
        e.tentative ? el("span", { class: "tag" }, t("calendar.tentative")) : "",
        e.role === "guest" && ["needs-action", "declined"].includes(answerKey(e.answer))
          ? el("span", { class: "tag", "data-testid": "event-my-answer" }, t(`answer.${answerKey(e.answer)}`))
          : "",
        e.location ? el("span", { class: "calendar-where muted" }, e.location) : "",
      ),
    ),
    el(
      "div",
      { class: "calendar-more" },
      el("p", {}, eventWhen(e)),
      e.repeats ? el("p", { class: "muted", "data-testid": "event-repeats" }, icon("sync"), repeatText(e.repeat)) : "",
      e.location ? el("p", {}, ...withLinks(e.location)) : "",
      about ? el("p", { class: "calendar-about" }, ...withLinks(about)) : "",
      ...(e.guests ? peopleOf({ organizer: e.organizer, guests: e.attendees }) : []),
      el("p", { class: "muted" }, el("span", { class: "calendar-dot" }), name),
      ...eventActions(e, key),
    ),
  );
  return calendarColor(item, e.calendar);
}

// repeatText says how an event repeats: "Every 2 weeks, Mon and Thu, until
// Jan 31, 2027".
function repeatText(repeat) {
  if (!repeat || repeat.freq === "other") {
    return t("calendar.repeats");
  }
  const parts = [repeat.interval > 1 ? t(`event.every.${repeat.freq}`, { n: repeat.interval }) : t(`event.repeat.${repeat.freq}`)];
  if (repeat.days) {
    parts.push(new Intl.ListFormat(dateLocale()).format(repeat.days.map((day) => weekdayName(day, calWeekday))));
  }
  if (repeat.until) {
    parts.push(t("event.until", { date: calRangeFormat.format(dayOfKey(repeat.until)) }));
  } else if (repeat.count) {
    parts.push(t("event.times", { n: repeat.count }));
  }
  return parts.join(", ");
}

// The days of the week as the API names them, from Monday on.
const weekdayKeys = ["MO", "TU", "WE", "TH", "FR", "SA", "SU"];

function weekdayName(key, format) {
  return format.format(new Date(2024, 0, 1 + weekdayKeys.indexOf(key))); // that was a Monday
}

function weekdayOf(date) {
  return weekdayKeys[(date.getDay() + 6) % 7];
}

// eventActions is what can be done with an event, or why nothing can.
function eventActions(e, key) {
  if (!writableCalendars().some((c) => c.id === e.calendar)) {
    return []; // holidays, or somebody else's
  }
  if (e.role === "guest") {
    return [answerButtons(e.answer, (answer, buttons) => answerEvent(e, answer, buttons))];
  }
  if (e.guests && e.role !== "organizer") {
    return [el("p", { class: "muted", "data-testid": "event-locked" }, t("error.event_guests"))];
  }
  return [
    el(
      "p",
      { class: "event-actions" },
      el("button", { type: "button", "data-key": `edit-${key}`, "data-testid": "event-edit-button", onclick: () => openEventDialog(e) }, icon("edit"), t("event.edit")),
      el("button", { type: "button", "data-testid": "event-delete-button", onclick: () => deleteEvent(e) }, icon("trash"), t("event.delete")),
    ),
  ];
}

// eventTime is when the event is on that day. Of one over several days the
// first says when it begins and the last when it ends.
function eventTime(e, day) {
  const begins = dayKey(day) === dayKey(e.first);
  const ends = dayKey(day) === dayKey(e.last);
  if (e.all_day || (!begins && !ends)) {
    return t("calendar.allDay");
  }
  if (begins && ends) {
    return e.end > e.start ? `${clockTime(e.start)}–${clockTime(e.end)}` : clockTime(e.start);
  }
  return begins ? `${clockTime(e.start)} –` : `– ${clockTime(e.end)}`;
}

// eventWhen is the same in full: "Thursday, 24 December 2026, 09:00–09:30".
function eventWhen(e) {
  const oneDay = dayKey(e.first) === dayKey(e.last);
  if (e.all_day) {
    return calFullFormat.formatRange(e.first, e.last);
  }
  return oneDay
    ? `${calFullFormat.format(e.first)}, ${eventTime(e, e.first)}`
    : `${calFullFormat.format(e.start)}, ${clockTime(e.start)} – ${calFullFormat.format(e.end)}, ${clockTime(e.end)}`;
}

// plainText makes text of a description that is written in HTML, as Google
// Calendar does. DOMParser runs nothing and loads nothing, and only the
// text is taken from it: anyone who sends an invitation can write one.
function plainText(text) {
  if (!/<(a|b|i|u|p|br|div|span|ul|ol|li|strong|em|html|table|h[1-6])(\s[^>]*)?\/?>/i.test(text)) {
    return text.trim();
  }
  const html = text.replace(/<br(\s[^>]*)?\/?>|<\/(p|div|li|tr|h[1-6])>/gi, "$&\n");
  const { body } = new DOMParser().parseFromString(html, "text/html");
  for (const node of body.querySelectorAll("script, style")) {
    node.remove();
  }
  // Where a link leads is part of the text: "Join the call https://...".
  for (const a of body.querySelectorAll("a[href]")) {
    const href = a.getAttribute("href").trim();
    if (/^https?:/i.test(href) && !a.textContent.includes(href)) {
      a.append(` ${href}`);
    }
  }
  return body.textContent.replace(/\n{3,}/g, "\n\n").trim();
}

// withLinks returns the text in pieces, its web addresses as links. The
// text of a link is the address itself, so it cannot pretend to be another.
function withLinks(text) {
  return text
    .split(/(https?:\/\/[^\s<>"]*[^\s<>"'.,;:!?)\]])/i)
    .map((piece, i) => (i % 2 === 1 ? el("a", { href: piece, target: "_blank", rel: "noopener noreferrer" }, piece) : piece));
}

// pickDay chooses a day. In a year that shows this day alone, and the same
// day again shows its month.
function pickDay(day) {
  if (cal.view === "year") {
    const again = cal.onlyDay && cal.month !== null && dayKey(day) === dayKey(cal.day);
    cal.onlyDay = !again;
    cal.month = day.getMonth();
  }
  cal.day = day;
  showCalendar(false, `day-${dayKey(day)}`).catch(showError);
}

// pickMonth shows one month of the year, or with null all of them.
function pickMonth(month) {
  const today = startOfDay(new Date());
  const year = cal.day.getFullYear();
  cal.month = month;
  cal.onlyDay = false;
  if (month !== null) {
    cal.day = today.getFullYear() === year && today.getMonth() === month ? today : new Date(year, month, 1);
  }
  showCalendar(false, month === null ? null : `month-${month}`).catch(showError);
}

// turnCalendar goes by months, or with a year by years. The day chosen is
// then the first one, or today in the month that has it.
function turnCalendar(by) {
  const today = startOfDay(new Date());
  const year = cal.day.getFullYear();
  if (cal.view === "year") {
    cal.day = new Date(year + by, cal.month ?? 0, 1);
    cal.onlyDay = false;
  } else {
    cal.day = new Date(year, cal.day.getMonth() + by, 1);
  }
  if (cal.day.getFullYear() === today.getFullYear() && cal.day.getMonth() === today.getMonth()) {
    cal.day = today;
  }
  showCalendar().catch(showError);
}

// toggleCalendar hides the events of one calendar, or shows them again.
// This browser remembers it.
function toggleCalendar(id) {
  if (!cal.hidden.delete(id)) {
    cal.hidden.add(id);
  }
  saveSetting("hiddenCalendars", [...cal.hidden]);
  sortByDay();
  drawCalendar();
}

// setCalendar opens or closes the panel.
function setCalendar(open) {
  cal.open = open;
  $("calendar").classList.toggle("open", open);
  $("calendar-button").ariaExpanded = String(open);
  if (open) {
    showCalendar(true).catch(showError);
  }
}

// openCalendar opens it with the next seven days, whatever it showed last.
//
// On a phone the panel is like a page of its own, so the phone's Back must
// close it: it gets an entry in the browser's history, at the same address.
function openCalendar() {
  Object.assign(cal, { view: "days7", day: startOfDay(new Date()), month: null, onlyDay: false });
  if (phone.matches && !history.state?.calendar) {
    history.pushState({ calendar: true }, "");
  }
  setCalendar(true);
}

function closeCalendar() {
  if (phone.matches && history.state?.calendar) {
    history.back(); // the popstate below closes it
  } else {
    setCalendar(false);
  }
  $("calendar-button").focus();
}

// Going back, or on to another address such as New message.
window.addEventListener("popstate", (event) => {
  const open = Boolean(event.state?.calendar);
  if (phone.matches && open !== cal.open && !state.signedOut) {
    setCalendar(open);
  }
});

$("calendar-button").addEventListener("click", () => (cal.open ? closeCalendar() : openCalendar()));
$("calendar-close").addEventListener("click", closeCalendar);
$("calendar-previous").addEventListener("click", () => turnCalendar(-1));
$("calendar-next").addEventListener("click", () => turnCalendar(1));
for (const [id, key] of [["calendar-previous", "calendar.previous"], ["calendar-next", "calendar.next"]]) {
  document.getElementById(id).title = t(key);
  document.getElementById(id).ariaLabel = t(key);
}
$("calendar-today").addEventListener("click", () => {
  cal.day = startOfDay(new Date());
  if (cal.view === "year") {
    cal.month = cal.day.getMonth();
    cal.onlyDay = true;
  }
  showCalendar().catch(showError);
});
$("calendar-all").addEventListener("click", () => {
  if (cal.onlyDay) {
    cal.onlyDay = false;
    showCalendar().catch(showError);
  } else {
    pickMonth(null);
  }
});
$("calendar-view").addEventListener("change", (event) => {
  cal.view = event.target.value;
  cal.month = null;
  cal.onlyDay = false;
  showCalendar().catch(showError);
});
$("calendar-grid").addEventListener("click", (event) => {
  const key = event.target.closest("[data-day]")?.dataset.day;
  if (key) {
    pickDay(dayOfKey(key));
  }
});
$("calendar-grid").addEventListener("keydown", (event) => {
  const by = { ArrowLeft: -1, ArrowRight: 1, ArrowUp: -7, ArrowDown: 7 }[event.key];
  const key = event.target.dataset.day;
  if (by && key) {
    event.preventDefault(); // no scrolling
    pickDay(addDays(dayOfKey(key), by));
  }
});
$("calendar").addEventListener("keydown", (event) => {
  if (event.key === "Escape") {
    event.stopPropagation(); // not for the ticked messages
    closeCalendar();
  }
});

// --- A new event, or one to change --------------------------------------------

// What the event dialog was last opened for: event, null for a new one;
// before, the form as it was opened, to send only what changed; start, the
// beginning last put in, by which the end moves along; and repeat, whether
// the user has touched how it repeats. If not, the days of the week move
// along with the beginning, here and on the server.
let eventEdit = null;

function writableCalendars() {
  return cal.calendars.filter((c) => !c.read_only);
}

// openEventDialog opens the form with the event in it, or for a new one: on
// the chosen day, at the next full hour if that is today.
function openEventDialog(e = null) {
  const now = new Date();
  const today = dayKey(cal.day) === dayKey(now);
  let start = new Date(cal.day.getFullYear(), cal.day.getMonth(), cal.day.getDate(), today ? now.getHours() + 1 : 9);
  let end = new Date(start.getTime() + 3600 * 1000);
  if (e) {
    // The form has the last day, not the one after it.
    [start, end] = [e.start, e.all_day ? e.last : e.end];
  }
  $("event-form").reset();
  $("event-dialog-title").textContent = t(e ? "event.editTitle" : "event.new");
  $("event-title").value = e?.title ?? "";
  $("event-location").value = e?.location ?? "";
  $("event-description").value = plainText(e?.description ?? "");
  $("event-guests").value = guestsOf(e).map((p) => p.email).join(", ");
  $("event-guests").setCustomValidity("");
  $("event-all-day").checked = e?.all_day ?? false;
  putEventTime("start", start);
  putEventTime("end", end);
  if (e?.all_day) {
    // For when it gets an hour after all.
    $("event-start-time").value = "09:00";
    $("event-end-time").value = "10:00";
  }
  showEventTimes();
  putRepeat(e?.repeat ?? null, start);

  const calendars = writableCalendars();
  const severalAccounts = new Set(calendars.map((c) => c.account)).size > 1;
  $("event-calendar-field").hidden = e !== null || calendars.length < 2;
  $("event-calendar").replaceChildren(
    ...calendars.map((c) => {
      const account = state.accounts.find((a) => a.id === c.account);
      return el("option", { value: String(c.id) }, severalAccounts && account ? `${c.name} (${account.email})` : c.name);
    }),
  );
  // The one the last new event went into, if it is still there.
  const last = readSetting("eventCalendar", 0);
  $("event-calendar").value = String(calendars.some((c) => c.id === last) ? last : calendars[0]?.id);

  $("event-error").hidden = true;
  $("event-fields").disabled = false;
  eventEdit = { event: e, before: eventForm(), start: eventMoment("start"), repeat: false };
  $("event-dialog").showModal();
  $("event-title").focus();
}

// The seven days of a weekly event, to tick.
$("event-days").replaceChildren(
  ...weekdayKeys.map((key) =>
    el(
      "label",
      { title: weekdayName(key, calWeekdayLong) },
      el("input", { type: "checkbox", value: key, ariaLabel: weekdayName(key, calWeekdayLong), "data-testid": `event-day-${key.toLowerCase()}` }),
      weekdayName(key, calWeekday),
    ),
  ),
);
const eventInterval = el("input", { type: "number", min: "1", max: "999", required: true, ariaLabel: t("event.interval"), "data-testid": "event-interval" });

function eventDays() {
  return [...$("event-days").querySelectorAll("input")];
}

// putRepeat puts how an event repeats into the form; null is not at all.
function putRepeat(repeat, start) {
  const select = $("event-repeat");
  select.querySelector('[value="other"]').hidden = repeat?.freq !== "other";
  select.value = repeat?.freq ?? "never";
  eventInterval.value = String(repeat?.interval ?? 1);
  const days = repeat?.days ?? [weekdayOf(start)];
  for (const box of eventDays()) {
    box.checked = days.includes(box.value);
  }
  $("event-ends").value = repeat?.until ? "until" : repeat?.count ? "count" : "never";
  $("event-until").value = repeat?.until ?? dayKey(new Date(start.getFullYear(), start.getMonth() + 3, start.getDate()));
  $("event-count").value = String(repeat?.count ?? 10);
  showRepeat();
}

// showRepeat shows the fields that belong to what is chosen. The others are
// disabled, so they need not be right.
function showRepeat() {
  const freq = $("event-repeat").value;
  const more = !["never", "other"].includes(freq);
  $("event-repeat-more").hidden = !more;
  if (more) {
    $("event-every").replaceChildren(...tNodes(`event.every.${freq}`, { n: eventInterval }, Number(eventInterval.value) || 1));
  }
  eventInterval.disabled = !more;
  $("event-days").hidden = freq !== "weekly";
  for (const [field, ends] of [[$("event-until"), "until"], [$("event-count"), "count"]]) {
    field.hidden = $("event-ends").value !== ends;
    field.disabled = !more || field.hidden;
  }
}

// repeatForm is how the event repeats by the form, as the API takes it.
function repeatForm() {
  const freq = $("event-repeat").value;
  if (["never", "other"].includes(freq)) {
    return { freq };
  }
  const repeat = { freq, interval: Number(eventInterval.value) };
  if (freq === "weekly") {
    repeat.days = eventDays().filter((box) => box.checked).map((box) => box.value);
  }
  if ($("event-ends").value === "until") {
    repeat.until = $("event-until").value;
  } else if ($("event-ends").value === "count") {
    repeat.count = Number($("event-count").value);
  }
  return repeat;
}

$("event-repeat").closest(".event-repeat").addEventListener("change", (event) => {
  eventEdit.repeat = true;
  if (event.target === eventInterval) {
    const typing = document.activeElement === eventInterval;
    showRepeat(); // "week" or "weeks"
    if (typing) {
      eventInterval.focus();
    }
    return;
  }
  showRepeat();
});

function putEventTime(which, date) {
  document.getElementById(`event-${which}-date`).value = dayKey(date);
  document.getElementById(`event-${which}-time`).value = clockTime(date);
}

// eventMoment is the beginning or the end in the form as a Date, or null
// while it is not filled in. Of whole days it is midnight.
function eventMoment(which) {
  const day = document.getElementById(`event-${which}-date`).value;
  const time = document.getElementById(`event-${which}-time`).value;
  if (!day || (!time && !$("event-all-day").checked)) {
    return null;
  }
  const date = dayOfKey(day);
  if (!$("event-all-day").checked) {
    date.setHours(...time.split(":").map(Number));
  }
  return date;
}

// showEventTimes hides the hours of an event that takes whole days. A field
// that is disabled need not be filled in.
function showEventTimes() {
  for (const field of [$("event-start-time"), $("event-end-time")]) {
    field.hidden = $("event-all-day").checked;
    field.disabled = $("event-all-day").checked;
  }
}

// eventForm is what the form says, as the API takes it. Its times are null
// while they are not filled in.
function eventForm() {
  const allDay = $("event-all-day").checked;
  const [start, end] = [eventMoment("start"), eventMoment("end")];
  const text = (date) => date && (allDay ? dayKey(date) : date.toISOString());
  return {
    title: $("event-title").value.trim(),
    location: $("event-location").value.trim(),
    description: $("event-description").value.trim(),
    all_day: allDay,
    start: text(start),
    end: text(allDay && end ? addDays(end, 1) : end),
    repeat: repeatForm(),
    guests: $("event-guests").value,
  };
}

// guestsOf is who an event invites, for the form: without the organizer,
// who is the user, and without rooms.
function guestsOf(e) {
  return (e?.attendees ?? []).filter((p) => p.answer && !sameAddress(p.email, e.organizer?.email));
}

// readGuests reads the Guests field: addresses split by commas, semicolons
// or lines, "Ana <ana@example.com>" too. It returns null if one is not an
// address.
function readGuests(text, known) {
  const guests = [];
  for (const part of text.split(/[,;\n]+/)) {
    const item = part.trim();
    if (!item) {
      continue;
    }
    const angle = item.match(/^(.*)<([^<>\s]+)>$/);
    const email = (angle ? angle[2] : item).trim();
    if (!/^[^\s@<>"]+@[^\s@<>"]+\.[^\s@<>"]+$/.test(email)) {
      return null;
    }
    if (!guests.some((g) => sameAddress(g.email, email))) {
      const name = angle ? angle[1].trim().replace(/^"(.*)"$/, "$1") : known.find((p) => sameAddress(p.email, email))?.name ?? "";
      guests.push({ email, name });
    }
  }
  return guests;
}

// When the beginning moves, the end moves along, so the event stays as long
// as it was.
function moveEventEnd() {
  const [start, end] = [eventMoment("start"), eventMoment("end")];
  if (!start || !end) {
    return;
  }
  const by = start - eventEdit.start;
  const days = Math.round((startOfDay(start) - startOfDay(eventEdit.start)) / 86400000);
  eventEdit.start = start;
  if (!eventEdit.repeat && days !== 0) {
    const boxes = eventDays();
    const ticked = boxes.map((box) => box.checked);
    boxes.forEach((box, i) => {
      box.checked = ticked[(((i - days) % 7) + 7) % 7];
    });
  }
  if ($("event-all-day").checked) {
    // By days, since one of them may have 23 hours or 25.
    $("event-end-date").value = dayKey(addDays(end, Math.round(by / 86400000)));
  } else {
    putEventTime("end", new Date(end.getTime() + by));
  }
}

function eventError(text) {
  $("event-error").textContent = text;
  $("event-error").hidden = false;
}

$("event-new").addEventListener("click", () => openEventDialog());
$("event-cancel").addEventListener("click", () => $("event-dialog").close());
$("event-dialog-close").addEventListener("click", () => $("event-dialog").close());
$("event-start-date").addEventListener("change", moveEventEnd);
$("event-start-time").addEventListener("change", moveEventEnd);
$("event-all-day").addEventListener("change", () => {
  showEventTimes();
  eventEdit.start = eventMoment("start") ?? eventEdit.start;
});

$("event-form").addEventListener("submit", async (submit) => {
  submit.preventDefault();
  const edit = eventEdit;
  const { event, before } = edit;
  // The dialog may be closed, or open for another event, by the time the
  // server answers.
  const open = () => $("event-dialog").open && eventEdit === edit;
  const form = eventForm();
  if (form.end < form.start || (form.all_day && form.end === form.start)) {
    eventError(t("error.event_ends_before"));
    return;
  }
  const body = {};
  for (const name of ["title", "location", "description"]) {
    if (event ? form[name] !== before[name] : form[name]) {
      body[name] = form[name];
    }
  }
  if (!event || form.start !== before.start || form.end !== before.end || form.all_day !== before.all_day) {
    Object.assign(body, { start: form.start, end: form.end, all_day: form.all_day, tz: timeZone });
  }
  if (event ? edit.repeat && JSON.stringify(form.repeat) !== JSON.stringify(before.repeat) : form.repeat.freq !== "never") {
    body.repeat = form.repeat;
  }
  const guests = readGuests(form.guests, guestsOf(event));
  if (!guests) {
    eventError(t("error.invalid_guest"));
    $("event-guests").focus();
    return;
  }
  const had = readGuests(before.guests, []) ?? [];
  const same = guests.length === had.length && guests.every((g) => had.some((h) => sameAddress(h.email, g.email)));
  if (event ? !same : guests.length > 0) {
    body.guests = guests;
  }
  if (event && Object.keys(body).length === 0) {
    $("event-dialog").close();
    return;
  }
  if (event?.repeats) {
    // How it repeats is no matter of one day.
    const scope = await askScope({ title: t("scope.saveTitle"), ok: t("label.save"), one: !body.repeat });
    if (!scope || !open()) {
      return;
    }
    Object.assign(body, { scope, occurrence: event.occurrence });
  }
  const calendar = event?.calendar ?? Number($("event-calendar").value);
  $("event-error").hidden = true;
  $("event-fields").disabled = true;
  try {
    if (event) {
      await send("PATCH", `/api/calendar/events/${event.event}`, { ...body, version: event.version });
    } else {
      await send("POST", "/api/calendar/events", { ...body, calendar });
    }
  } catch (err) {
    // The form may be about an event that is no more, or not like that.
    const outdated = event && ["event_changed", "event_not_found"].includes(err.body?.code);
    if (open() && !outdated) {
      $("event-fields").disabled = false;
      eventError(err.message);
      return;
    }
    if (open()) {
      $("event-dialog").close();
    }
    showError(err);
    showCalendar(true).catch(showError);
    return;
  }
  if (open()) {
    $("event-dialog").close();
  }
  if (!event) {
    saveSetting("eventCalendar", calendar);
  }
  showNotice(t(event ? "event.saved" : "event.created"));
  // The calendar shows it, wherever it went.
  if (cal.hidden.delete(calendar)) {
    saveSetting("hiddenCalendars", [...cal.hidden]);
  }
  const { first, last } = readEvent({ event: 0, ...form });
  const [from, to] = calendarSpan();
  if (first >= to || last < from) {
    Object.assign(cal, { view: cal.view === "year" ? "days7" : cal.view, day: first, month: null, onlyDay: false });
  }
  await showCalendar(true).catch(showError);
});

// The browser tells of a dialog's closing a moment later. If the question is
// open again by then, that was about the one before.
let answerScope = null;
$("scope").addEventListener("close", () => {
  const dialog = $("scope");
  if (!dialog.open) {
    answerScope?.(dialog.returnValue === "ok" ? dialog.querySelector("input:checked").value : null);
  }
});

// askScope asks how much of a repeating event is meant. It answers with
// "this", unless one is false, "following" or "all", or null for Cancel.
function askScope({ title, text = "", ok, okIcon = "ok", danger = false, one = true }) {
  const dialog = $("scope");
  $("scope-title").textContent = title;
  $("scope-text").textContent = text;
  $("scope-text").hidden = text === "";
  $("scope-this-choice").hidden = !one;
  dialog.querySelector(`[value="${one ? "this" : "following"}"]`).checked = true;
  setLabel($("scope-ok"), okIcon, ok);
  $("scope-ok").className = danger ? "danger" : "primary";
  dialog.returnValue = ""; // Escape leaves it as it is
  answerScope?.(null);
  dialog.showModal();
  dialog.querySelector("input:checked").focus();
  return new Promise((resolve) => {
    answerScope = resolve;
  });
}

async function deleteEvent(e) {
  const question = {
    title: t("event.deleteTitle", { title: e.title || t("calendar.noTitle") }),
    text: t("event.deleteText"),
    ok: t("event.delete"),
    okIcon: "trash",
    danger: true,
  };
  const query = new URLSearchParams({ version: e.version });
  if (e.repeats) {
    const scope = await askScope(question);
    if (!scope) {
      return;
    }
    query.set("scope", scope);
    query.set("occurrence", e.occurrence);
  } else if (!(await ask(question))) {
    return;
  }
  try {
    await send("DELETE", `/api/calendar/events/${e.event}?${query}`);
    showNotice(t("event.deleted"));
  } catch (err) {
    showError(err);
  }
  await showCalendar(true).catch(showError);
}

// --- The clock at the bottom right -------------------------------------------
//
// The date and time, "20.12.2026 15:41": day first and 24 hours in every
// language, so it does not follow dateLocale as the other dates do.
const longDateFormat = new Intl.DateTimeFormat(dateLocale(), { dateStyle: "full" });
let clockTimer;

function drawClock() {
  const now = new Date();
  const date = `${twoDigits(now.getDate())}.${twoDigits(now.getMonth() + 1)}.${now.getFullYear()}`;
  $("clock").textContent = `${date}\u2002${clockTime(now)}`; // an en space, a bit wider than a usual one
  $("clock").title = `${longDateFormat.format(now)} · ${t("calendar.title")}`; // with the day of the week
  if (cal.open && cal.drawnOn !== dayKey(now)) {
    drawCalendar(); // past midnight: another day is today
  }

  // Again when the minute turns, not every 60 seconds from now: that could
  // be up to a minute late.
  clearTimeout(clockTimer);
  clockTimer = setTimeout(drawClock, 60_000 - (now.getTime() % 60_000));
}

drawClock();
$("clock").addEventListener("click", () => (cal.open ? closeCalendar() : openCalendar()));
// Timers stand still while a computer sleeps, and the browser holds them
// back in a hidden tab: right again as soon as the page is seen.
document.addEventListener("visibilitychange", () => {
  if (!document.hidden) {
    drawClock();
  }
});

// waitForSync waits until syncEvents reaches target: the server's "sync"
// event says a sync is done, and waiting for it costs no requests. It
// returns what the syncs since event number from brought: how many new
// messages, and the accounts whose sync failed. While the event stream is
// not open (just after loading, or while the server restarts) it asks GET
// /api/sync of each account every second instead, the polling the API's 202
// answer asks for. With the stream open it still asks every 15 seconds, in
// case the stream broke meanwhile and the events were lost.
async function waitForSync(from, target, ids) {
  for (;;) {
    if (syncEvents >= target) {
      const done = recentSyncs.filter((e) => e.n > from);
      return {
        new: done.reduce((sum, e) => sum + e.new, 0),
        failed: done.filter((e) => e.failed).map((e) => e.account),
      };
    }
    const open = source?.readyState === EventSource.OPEN;
    await Promise.race([nextSyncEvent(), sleep(open ? 15000 : 1000)]);
    if (syncEvents >= target) {
      continue; // the events came
    }
    const statuses = await Promise.all(ids.map((id) => api(`/api/sync?account=${id}`)));
    if (statuses.every((s) => !s.running)) {
      return {
        new: statuses.reduce((sum, s) => sum + (s.last?.new ?? 0), 0),
        failed: ids.filter((_, i) => statuses[i].error),
        asked: true,
      };
    }
  }
}

// Sync mail: on the start page, and beside the search box on every page.
const syncButtons = document.querySelectorAll(".sync-button");
for (const button of syncButtons) {
  button.addEventListener("click", () => {
    startSync().catch(showError);
  });
}

// --- Theme ---------------------------------------------------------------------

// setTheme switches between "system", "light" and "dark" and remembers the
// choice in this browser. theme.js applies it again on the next visit.
function setTheme(theme) {
  if (theme === "system") {
    delete document.documentElement.dataset.theme;
  } else {
    document.documentElement.dataset.theme = theme;
  }
  // The bar above an installed app: the header's colour of this theme, or
  // with "system" each tag's own colour again (light, dark).
  const [light, dark] = document.querySelectorAll('meta[name="theme-color"]');
  light.content = theme === "dark" ? "#060a13" : "#e7e2d7";
  dark.content = theme === "light" ? "#e7e2d7" : "#060a13";
  try {
    if (theme === "system") {
      localStorage.removeItem("theme");
    } else {
      localStorage.setItem("theme", theme);
    }
  } catch {
    // Storage blocked: the theme still applies until the page is closed.
  }
}

// The menu's three choices are radio buttons named "theme": tick the one in
// use. A change on any of them reaches the fieldset around them.
const savedTheme = document.documentElement.dataset.theme ?? "system";
$("theme-choice").querySelector(`input[value="${savedTheme}"]`).checked = true;
$("theme-choice").addEventListener("change", (event) => {
  setTheme(event.target.value);
});

// --- Language --------------------------------------------------------------------

// One choice per language, with its flag and its code; the full name, in
// the language itself, shows on hover and is what a screen reader says. A
// choice reloads the page, which then draws everything in that language.
for (const code of languages) {
  const input = el("input", { type: "radio", name: "language", value: code, ariaLabel: languageNames[code] });
  input.checked = code === language();
  $("language-choice").append(
    el("label", { title: languageNames[code] }, input, flag(code), el("span", { ariaHidden: "true" }, code.toUpperCase())),
  );
}
$("language-choice").addEventListener("change", (event) => {
  setLanguage(event.target.value);
  location.reload();
});

// --- User menu -----------------------------------------------------------------

// The menu opens below its button, against its right edge. A popover is
// drawn above the page rather than inside the header, so its place is set
// just before it opens, from where the button is now.
$("user-menu").addEventListener("beforetoggle", (event) => {
  if (event.newState !== "open") {
    return;
  }
  const button = $("user-button").getBoundingClientRect();
  $("user-menu").style.top = `${button.bottom + 6}px`;
  $("user-menu").style.right = `${document.documentElement.clientWidth - button.right}px`;
});

function closeUserMenu() {
  if ($("user-menu").matches(":popover-open")) {
    $("user-menu").hidePopover();
  }
}

// --- Live updates ------------------------------------------------------------

// listen keeps a connection to /api/events open (Server-Sent Events). The
// server sends an event after every sync, whoever started it: the timer, the
// mail server reporting new mail, or the Sync button in another tab. When a
// sync changed something, the list is loaded again; an open message stays
// open. EventSource reconnects by itself when the connection breaks, for
// example while the server restarts.
let source = null; // the open EventSource, while logged in

// syncEvents counts the "sync" events this page has received, of every
// account, and recentSyncs keeps the latest ones, each with its number n.
// Waiting for syncs is waiting for the count to grow; nextSyncEvent gives a
// promise that the next event keeps.
let syncEvents = 0;
let recentSyncs = [];
let syncEventWaiters = [];

function nextSyncEvent() {
  return new Promise((resolve) => syncEventWaiters.push(resolve));
}

function listen() {
  stopListening();
  source = new EventSource("/api/events");
  // After a network error EventSource tries again by itself. An answer such
  // as 401 closes it for good, so ask the server whether the session still
  // exists; api shows the login form if it does not.
  source.addEventListener("error", () => {
    if (source?.readyState === EventSource.CLOSED) {
      api("/api/me").catch(() => {});
    }
  });
  // "mailbox": one mailbox was synced and changed. INBOX is synced first, so
  // its news comes before the other mailboxes are done.
  source.addEventListener("mailbox", (event) => {
    const changed = JSON.parse(event.data);
    // Every account has an INBOX: the account says which one changed.
    const shown = state.mailbox?.names ?? [state.mailbox?.name];
    if (changed.account === state.mailbox?.account && shown.includes(changed.mailbox)) {
      reloadList().catch(showError);
    } else {
      refreshCounts().catch(showError);
    }
  });
  // "calendar": events in an account's calendars changed.
  source.addEventListener("calendar", () => {
    if (cal.open) {
      showCalendar(true).catch(showError);
    }
  });
  // "sync": a whole sync finished.
  source.addEventListener("sync", (event) => {
    const done = JSON.parse(event.data);
    syncEvents += 1;
    syncLine.finished.set(done.account, Date.now());
    if (done.failed) {
      syncLine.failed.add(done.account);
    } else {
      syncLine.failed.delete(done.account);
    }
    drawSyncLine();
    recentSyncs = [...recentSyncs.slice(-49), { ...done, n: syncEvents }];
    const waiters = syncEventWaiters;
    syncEventWaiters = [];
    for (const resolve of waiters) {
      resolve();
    }
    // A newly added account has mailboxes now that the page does not know.
    if (done.account === wizard.account?.id) {
      wizard.synced = true;
    }
    if (!state.mailboxes.some((m) => m.account === done.account) || done.account === wizard.account?.id) {
      refreshCounts().catch(showError);
    }
    if (done.new > 0) {
      $("sync-status").textContent = t("sync.new", { n: done.new });
      if (state.page === "home" && done.account === dash.account) {
        loadStats().catch(showError); // count the new mail too
      }
    }
  });
}

function stopListening() {
  source?.close();
  source = null;
}

// reloadList loads the counts and the shown list again, and keeps the list
// scrolled where it was.
async function reloadList() {
  const pane = $("list-pane");
  const top = pane.scrollTop;
  const ticked = [...selected];
  await loadMailboxes();
  await showMailbox(state.mailbox);
  pane.scrollTop = top;
  for (const id of ticked) {
    if (listData.has(id)) {
      selected.add(id);
    }
  }
  drawBulk();
}

// --- Navigation ----------------------------------------------------------------

// The address bar says what is shown:
//
//	#/mailbox/3              the list of mailbox 3
//	#/mailbox/3/message/42   that list, with message 42 open
//	#/compose                a new message
//	#/search/<words>         the messages that match, of every account
//	#/search/<words>/message/42  those, with message 42 open
//	#/from/<words>           the messages whose sender matches, likewise
//	#/home                   the start page
//	#/accounts               the accounts, and adding one
//	#/ or nothing            the inbox of the first account
//
// (#/message/42, from before there were mailboxes, still opens the message.)
// Every change, by a click or by the browser's back button, comes through
// here, so going back works like on any other site.
function route() {
  clearError();
  const hash = location.hash;
  closeUserMenu(); // Accounts in the menu is a link
  setPage({ "#/home": "home", "#/accounts": "accounts", "#/users": state.admin ? "users" : null }[hash] ?? null);
  if (state.page) {
    return;
  }
  if (hash === "#/compose") {
    showCompose();
    return;
  }
  const inSearch = hash.match(/^#\/(search|from)\/([^/]+)(?:\/message\/(\d+))?$/);
  if (inSearch) {
    const searchIn = inSearch[1] === "from" ? "from" : "all";
    let q;
    try {
      q = decodeURIComponent(inSearch[2]);
    } catch {
      q = inSearch[2]; // a hand-made address with a stray %
    }
    if (state.listed !== searchKey(q, searchIn)) {
      showSearch(q, searchIn).catch(showError);
    }
    if (inSearch[3]) {
      openMessage(Number(inSearch[3])).catch(showError);
    } else {
      closeMessage();
    }
    return;
  }
  // A negative id is a view of another mailbox (see outgoingView).
  const inMailbox = hash.match(/^#\/mailbox\/(-?\d+)(?:\/message\/(\d+))?$/);
  const old = hash.match(/^#\/message\/(\d+)$/);

  let mb = inbox();
  if (inMailbox) {
    mb = state.mailboxes.find((m) => m.id === Number(inMailbox[1])) ?? mb;
  } else if (old && state.mailbox) {
    mb = state.mailbox;
  }
  if (mb?.id !== state.listed) {
    showMailbox(mb).catch(showError);
  }

  const messageId = inMailbox?.[2] ?? old?.[1];
  if (messageId) {
    openMessage(Number(messageId)).catch(showError);
  } else {
    closeMessage();
  }
}

// --- The start page ------------------------------------------------------------

// setPage shows a page, "home", "accounts" or "users", in place of the list and the
// open message, or with null goes back to them. The list stays loaded
// meanwhile, so going back to it is instant.
function setPage(name) {
  if (name === state.page) {
    return;
  }
  state.page = name;
  // The body's class is not "home": that is the class of the start page
  // section itself, and its padding would move the whole page.
  document.body.classList.toggle("on-page", Boolean(name));
  $("home").hidden = name !== "home";
  $("accounts").hidden = name !== "accounts";
  $("users").hidden = name !== "users";
  hideTemporaryPassword(); // shown once, and not left in the page
  if (name) {
    closeMessage();
  }
  if (name === "home") {
    drawHome();
    loadStats().catch(showError);
  } else if (name === "accounts") {
    drawAccounts();
  } else if (name === "users") {
    drawUsers().catch(showError);
  }
  showNav(); // no mailbox is the selected one on a page
}

// drawHome fills the start page: a greeting, the new mail, the dashboard
// and a card for each mailbox, under its account's name when there are more.
function drawHome() {
  $("home-greeting").textContent = t("home.greeting", { greeting: greeting(new Date()), name: state.username });
  $("home-count").replaceChildren(...newMailText(newMail()));
  const items = [];
  let account = null;
  // Not the views of other mailboxes: they have no counts of their own.
  for (const m of state.mailboxes.filter((b) => !b.source)) {
    if (manyAccounts() && m.account !== account) {
      account = m.account;
      items.push(el("li", { class: "home-account" }, accountLabel(account)));
    }
    items.push(
      el(
        "li",
        {},
        el(
          "a",
          { class: "home-card", href: `#/mailbox/${m.id}`, "data-testid": "home-mailbox-card", "data-role": m.role || "" },
          el("span", { class: "home-card-name" }, mailboxIcon(m), mailboxLabel(m)),
          showsUnread(m) && m.unread > 0 ? el("span", {}, ...tNodes("home.unread", { n: el("strong", {}, String(m.unread)) }, m.unread)) : "",
          el("span", { class: "muted" }, storedText(m)),
        ),
      ),
    );
  }
  items.push(
    el("li", {}, el("button", { class: "home-card home-add", type: "button", "data-testid": "home-add-account-button", onclick: openWizard }, el("span", {}, icon("plus"), " ", t("home.addAccount")))),
  );
  $("home-mailboxes").replaceChildren(...items);
}

// storedText says how many messages of a mailbox are stored. Until older
// mail has been fetched (see loadOlder) the server has more: "50+ messages".
function storedText(m) {
  return m.history_complete ? t("home.stored", { n: m.total }) : t("home.storedMore", { n: m.total });
}

function greeting(now) {
  const hour = now.getHours();
  if (hour < 12) {
    return t("home.morning");
  }
  return t(hour < 18 ? "home.afternoon" : "home.evening");
}

// --- The dashboard on the start page ----------------------------------------------
//
// What arrived in the last 7 or 30 days: tiles with the totals, a column per
// day split by kind, the top sender domains, the spam domains and the
// newsletters. The server counts from a few header fields of every message
// (see /api/stats); the page first draws what is counted already, then asks
// the server to count what is new, and draws again.

// The kinds of received mail, in the order they are stacked, bottom up. The
// colours are in app.css (--kind-person, ...), checked for colour blindness.
const KINDS = ["person", "newsletter", "automated", "spam"].map((key) => ({ key, label: t(`kind.${key}`) }));

const dash = {
  account: null, // the account counted: the first, or the one chosen
  days: 7, // the period shown: 7 first, which is quick; 30 when chosen
  gen: 0, // counts loadStats calls; an answer for an older one is dropped
};

// The browser's time zone, such as "Europe/Zagreb": a day on the chart
// starts at midnight here.
const timeZone = Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";
const weekdayFormat = new Intl.DateTimeFormat(dateLocale(), { weekday: "short" });
const dateFormat = new Intl.DateTimeFormat(dateLocale(), { weekday: "short", day: "numeric", month: "short" });
const dayMonthFormat = new Intl.DateTimeFormat(dateLocale(), { day: "numeric", month: "short" });

// loadStats draws the dashboard from what is counted, then has the server
// count what arrived since, and draws again. The first time a period is
// shown the counts are incomplete until the server is done; the page says
// so meanwhile.
async function loadStats() {
  const gen = ++dash.gen;
  // Nothing to count before the first account.
  $("dash").hidden = dash.account === null;
  if (dash.account === null) {
    return;
  }
  const days = dash.days;
  const query = `account=${dash.account}&days=${days}&tz=${encodeURIComponent(timeZone)}`;

  const counted = await api(`/api/stats?${query}`);
  if (gen !== dash.gen) {
    return;
  }
  drawStats(counted);
  setStatsStatus(counted.complete ? t("dash.updating") : t("dash.counting", { n: days }), !counted.complete);

  try {
    await send("POST", `/api/stats/refresh?${query}`);
  } catch (err) {
    if (gen === dash.gen) {
      setStatsStatus(t(err.status === 409 ? "dash.waiting" : "dash.unreachable"), false);
    }
    return;
  }
  if (gen !== dash.gen) {
    return;
  }
  const fresh = await api(`/api/stats?${query}`);
  if (gen !== dash.gen) {
    return;
  }
  drawStats(fresh);
  setStatsStatus(fresh.counted_at ? t("dash.updated", { time: timeFormat.format(new Date(fresh.counted_at)) }) : "", false);
}

// setStatsStatus says what the dashboard is doing. While counting is true
// the numbers are drawn faded: they are too low until the count is done.
function setStatsStatus(text, counting) {
  $("dash-status").textContent = text;
  $("dash").classList.toggle("counting", counting);
}

// received is how many messages of the kinds in KINDS a count holds.
function received(counts) {
  return KINDS.reduce((sum, k) => sum + counts[k.key], 0);
}

function percent(n, total) {
  return total > 0 ? t("dash.percent", { n: Math.round((n / total) * 100) }) : "";
}

function drawStats(stats) {
  const total = received(stats.totals);
  const tile = (label, value, sub, kind) =>
    el(
      "li",
      { class: "tile" },
      el("span", { class: "tile-label" }, kind ? el("i", { class: `swatch k-${kind}` }) : "", label),
      el("strong", { class: "tile-value" }, value.toLocaleString(dateLocale())),
      el("span", { class: "tile-sub" }, sub),
    );
  $("dash-tiles").replaceChildren(
    tile(t("dash.received"), total, t("dash.inDays", { n: dash.days })),
    ...KINDS.map((k) => tile(k.label, stats.totals[k.key], percent(stats.totals[k.key], total), k.key)),
    tile(t("dash.sent"), stats.totals.sent, t("dash.byYou")),
  );
  drawChart(stats.days);
  $("dash-senders").replaceChildren(...domainItems(stats.senders));
  $("dash-spam").replaceChildren(...domainItems(stats.spam_senders));
  $("dash-news").replaceChildren(...newsletterItems(stats.newsletters));
}

// localDay turns "2026-11-18" into midnight of that day here.
function localDay(date) {
  const [y, m, d] = date.split("-").map(Number);
  return new Date(y, m - 1, d);
}

// drawChart draws one column per day, its kinds stacked. The tallest day
// reaches 92% of the height, which leaves room for the gaps between parts.
function drawChart(days) {
  const peak = Math.max(0, ...days.map(received));
  $("dash-peak").textContent = peak > 0 ? t("dash.busiest", { n: peak }) : "";
  $("dash-legend").replaceChildren(
    ...KINDS.map((k) => el("span", {}, el("i", { class: `swatch k-${k.key}` }), k.label)),
  );

  const chart = $("dash-chart");
  chart.classList.toggle("many", days.length > 14);
  if (peak === 0) {
    chart.replaceChildren(el("p", { class: "dash-empty muted" }, t("dash.noMail")));
    $("dash-axis").replaceChildren();
    return;
  }
  chart.replaceChildren(
    ...days.map((day) => {
      const date = localDay(day.date);
      const parts = KINDS.filter((k) => day[k.key] > 0).map((k) => {
        const part = el("i", { class: `k-${k.key}` });
        part.style.height = `${(day[k.key] / peak) * 92}%`;
        return part;
      });
      const summary = KINDS.map((k) => t("dash.kindCount", { kind: k.label, n: day[k.key] })).join(", ");
      return el(
        "div",
        {
          class: "day",
          tabIndex: 0,
          ariaLabel: t("dash.dayLabel", { date: dateFormat.format(date), n: received(day), summary }),
          onpointerenter: (event) => showTip(event.currentTarget, day),
          onpointerleave: hideTip,
          onfocus: (event) => showTip(event.currentTarget, day),
          onblur: hideTip,
        },
        ...parts,
      );
    }),
  );
  // Under the columns: the weekday for a week; for a month the date of each
  // Monday only, so the labels do not run into each other.
  $("dash-axis").replaceChildren(
    ...days.map((day) => {
      const date = localDay(day.date);
      if (days.length <= 14) {
        return el("span", {}, weekdayFormat.format(date));
      }
      return el("span", {}, date.getDay() === 1 ? dayMonthFormat.format(date) : "");
    }),
  );
}

// showTip shows the numbers of one day above its column.
function showTip(column, day) {
  const tip = $("dash-tip");
  tip.replaceChildren(
    el("strong", {}, dateFormat.format(localDay(day.date))),
    ...KINDS.map((k) =>
      el("span", { class: "tip-row" }, el("i", { class: `swatch k-${k.key}` }), `${k.label} `, el("b", {}, String(day[k.key]))),
    ),
    el("span", { class: "tip-row muted" }, t("dash.tipSent", { n: day.sent })),
  );
  tip.hidden = false;
  // Centred over the column, but kept inside the chart at the edges.
  const plot = column.parentElement.parentElement;
  const center = column.offsetLeft + column.offsetWidth / 2;
  const half = tip.offsetWidth / 2;
  tip.style.left = `${Math.min(Math.max(center, half), plot.clientWidth - half)}px`;
}

function hideTip() {
  $("dash-tip").hidden = true;
}

// domainItems lists sender domains with a bar for their share.
function domainItems(list) {
  if (list.length === 0) {
    return [el("li", { class: "muted" }, t("dash.none"))];
  }
  const most = list[0].count;
  return list.map((d) => {
    const bar = el("span", { class: "bar" });
    bar.style.width = `${(d.count / most) * 100}%`;
    return el(
      "li",
      {},
      el("span", { class: "domain", title: d.domain }, d.domain),
      el("span", { class: "count" }, String(d.count)),
      bar,
    );
  });
}

// newsletterItems lists newsletters with how many issues came and how many
// of them were read, and the link to stop them.
function newsletterItems(list) {
  if (list.length === 0) {
    return [el("li", { class: "muted" }, t("dash.none"))];
  }
  return list.map((n) =>
    el(
      "li",
      {},
      el("span", { class: "news-name", title: n.address }, n.name),
      unsubscribeControl(n),
      el("span", { class: "news-meta" }, t("dash.issues", { n: n.count, read: n.read, domain: n.domain })),
    ),
  );
}

// unsubscribeControl is how a newsletter is left. Most offer a one-click
// unsubscribe (RFC 8058), or an address to mail: the server does those, and
// remembers it. Opening such a link would do nothing, since it waits for a
// POST. A web page is linked to, and the user goes on there.
function unsubscribeControl(n) {
  if (n.unsubscribed_at) {
    return el(
      "span",
      { class: "news-unsub done", title: t("dash.unsubscribedOn", { date: dayFormat.format(new Date(n.unsubscribed_at)) }) },
      t("dash.unsubscribed"),
    );
  }
  switch (n.unsubscribe_by) {
    case "one_click":
    case "mail":
      return el(
        "button",
        {
          class: "news-unsub link-button",
          type: "button",
          "data-testid": "dash-unsubscribe-button",
          onclick: (event) => unsubscribeFrom(n, event.currentTarget).catch(showError),
        },
        t("dash.unsubscribe"),
      );
    case "web":
      return unsubscribePage(n, t("dash.unsubscribe"));
    default:
      return "";
  }
}

// unsubscribePage links to the newsletter's own unsubscribe page.
function unsubscribePage(n, text) {
  return el("a", { class: "news-unsub", href: n.unsubscribe, target: "_blank", rel: "noopener noreferrer" }, text);
}

// unsubscribeFrom asks, then has the server unsubscribe from n. If the
// sender does not take it, its link may still lead to a page that does.
async function unsubscribeFrom(n, button) {
  const byMail = n.unsubscribe_by === "mail";
  const address = byMail ? decodeURIComponent(n.unsubscribe.slice("mailto:".length).split("?")[0]) : "";
  const yes = await ask({
    title: t("dash.unsubscribeTitle", { name: n.name }),
    text: byMail ? t("dash.unsubscribeByMail", { address }) : t("dash.unsubscribeOneClick"),
    ok: t("dash.unsubscribe"),
  });
  if (!yes) {
    return;
  }
  button.disabled = true;
  try {
    await send("POST", `/api/stats/unsubscribe?account=${dash.account}`, { newsletter: n.key });
  } catch (err) {
    button.disabled = false;
    if (err.body?.code === "unsubscribe_failed") {
      button.replaceWith(unsubscribePage(n, t("dash.unsubscribePage")));
    }
    throw err;
  }
  n.unsubscribed_at = new Date().toISOString();
  button.replaceWith(unsubscribeControl(n));
  showNotice(t("dash.unsubscribedFrom", { name: n.name }));
}

// The account choice, with more than one account.
$("dash-account").addEventListener("change", () => {
  dash.account = Number($("dash-account").value);
  loadStats().catch(showError);
});

// The period choice: 7 or 30 days. Choosing 30 the first time makes the
// server count the whole month, which takes a few seconds.
$("dash-period").addEventListener("change", (event) => {
  dash.days = Number(event.target.value);
  loadStats().catch(showError);
});

// --- Accounts ------------------------------------------------------------------
//
// The page at #/accounts lists the mail accounts and adds new ones. Adding
// asks only for the address and the password: the server guesses where the
// mail is, logs in to both servers to check the password, and starts
// syncing the account at once. Advanced shows the guess and lets it be
// changed.

const securityNames = { tls: "TLS", starttls: "STARTTLS", plain: t("accounts.noEncryption") };

// serversText says where an account's mail is, in one line.
function serversText(s) {
  return `IMAP ${s.imap_host}:${s.imap_port} · SMTP ${s.smtp_host}:${s.smtp_port}, ${securityNames[s.smtp_security] ?? s.smtp_security}`;
}

function drawAccounts() {
  const many = manyAccounts();
  // An arrow that moves the account up or down; at the top or the bottom
  // it is there, but disabled, so the arrows stay in line.
  const arrow = (a, i, by) => {
    const label = t(by < 0 ? "accounts.moveUp" : "accounts.moveDown");
    const edge = by < 0 ? i === 0 : i === state.accounts.length - 1;
    return el(
      "button",
      { type: "button", title: label, ariaLabel: label, disabled: edge, "data-testid": by < 0 ? "account-move-up-button" : "account-move-down-button", onclick: () => moveAccount(a.id, by) },
      icon(by < 0 ? "arrow-up" : "arrow-down"),
    );
  };
  $("account-list").replaceChildren(
    ...state.accounts.map((a, i) => {
      const card = el(
        "li",
        { class: "account-card", "data-testid": "account-card" },
        many ? el("div", { class: "account-order" }, arrow(a, i, -1), arrow(a, i, 1)) : "",
        el(
          "div",
          { class: "account-info" },
          el("strong", {}, a.name || a.email),
          a.name ? el("span", {}, a.email) : "",
          el("span", { class: "muted" }, serversText(a.servers)),
          el(
            "label",
            { class: "account-option", title: t("accounts.saveSentTitle") },
            el("input", { type: "checkbox", checked: a.save_sent, "data-testid": "account-save-sent", onchange: (event) => setSaveSent(a, event.target).catch(showError) }),
            el("span", {}, t("accounts.saveSent")),
          ),
        ),
        a.from_config
          ? el("span", { class: "tag", title: t("accounts.fromEnvTitle") }, t("accounts.fromEnv"))
          : el("button", { type: "button", "data-testid": "account-remove-button", onclick: () => removeAccount(a).catch(showError) }, t("accounts.remove")),
      );
      card.dataset.account = String(a.id);
      return card;
    }),
  );
  $("account-order-hint").hidden = !many;
}

// reloadAccounts fetches the accounts and their mailboxes again, after one
// was added or removed.
async function reloadAccounts() {
  await loadAccounts();
  await loadMailboxes();
  if (state.page === "accounts") {
    drawAccounts();
  }
  if (cal.open) {
    showCalendar(true).catch(showError); // calendars come and go with accounts
  }
}

// setSaveSent turns on or off the copy of sent mail HomeMail puts in the
// account's Sent mailbox, as the box now says; if that fails, the box goes
// back.
async function setSaveSent(a, box) {
  const on = box.checked;
  try {
    const changed = await send("PATCH", `/api/accounts/${a.id}`, { save_sent: on });
    a.save_sent = changed.save_sent;
  } catch (err) {
    box.checked = !on;
    throw err;
  }
  showNotice(t(on ? "notice.saveSentOn" : "notice.saveSentOff", { email: a.email }));
}

async function removeAccount(a) {
  // The text is the question, an empty line, and what it means.
  const [question, ...meaning] = t("confirm.removeAccount", { email: a.email }).split("\n\n");
  const sure = await ask({
    title: question,
    text: meaning.join("\n\n"),
    ok: t("accounts.remove"),
    okIcon: "trash",
    danger: true,
  });
  if (!sure) {
    return;
  }
  await send("DELETE", `/api/accounts/${a.id}`);
  if (state.mailbox?.account === a.id) {
    state.mailbox = null; // its list is gone; #/ shows the first inbox again
    state.listed = null;
  }
  await reloadAccounts();
  showNotice(t("notice.removed", { email: a.email }));
}

// --- The wizard that adds an account -----------------------------------------
//
// Four steps in a dialog: the address; the password, with what this
// provider needs for it (an app password, IMAP turned on); a login at both
// servers, each with a ✓ or a ✗ and what to do about it; and the first sync
// of the new account, until its inbox is there.

const wizard = {
  step: "address",
  discovery: null, // GET /api/accounts/guess for the address
  account: null, // the account once it is added
  synced: false, // its first sync is done
  gen: 0, // counts openings; a late answer for an earlier one is dropped
};

const wizardSteps = ["address", "password", "check", "done"];

// The fields under Advanced, with what the server would guess for each.
const wizardServerFields = [
  ["wz-imap-host", "imap_host"],
  ["wz-imap-port", "imap_port"],
  ["wz-smtp-host", "smtp_host"],
  ["wz-smtp-port", "smtp_port"],
];

function openWizard() {
  $("wizard-title").textContent = t(state.accounts.length === 0 ? "wizard.titleFirst" : "home.addAccount");
  wizard.gen += 1;
  wizard.discovery = null;
  wizard.account = null;
  wizard.synced = false;
  $("wizard-form").reset();
  $("wz-advanced").open = false;
  showWizardStep("address");
  $("wizard").showModal();
  $("wz-email").focus();
}

function closeWizard() {
  wizard.gen += 1; // whatever is still on its way is not for this one
  $("wizard").close();
}

// showWizardStep shows one step and sets the buttons for it.
function showWizardStep(step) {
  wizard.step = step;
  const at = wizardSteps.indexOf(step);
  for (const section of document.querySelectorAll(".wz-step")) {
    section.hidden = section.dataset.step !== step;
  }
  for (const li of document.querySelectorAll(".wizard-steps li")) {
    const i = wizardSteps.indexOf(li.dataset.step);
    li.className = i < at ? "done" : i === at ? "current" : "";
  }
  $("wz-back").hidden = step === "address" || step === "done";
  $("wz-back").disabled = false;
  $("wz-next").disabled = false;
  $("wz-next").textContent = t(
    { address: "wizard.next", password: "wizard.checkAndAdd", check: "wizard.retry", done: "wizard.openInbox" }[step],
  );
}

// drawProvider says who runs the address's mail and how to get a password
// that works there.
function drawProvider(d) {
  const p = d.provider;
  const items = [el("h3", {}, p.name ? p.name : t("wizard.providerAt", { domain: $("wz-email").value.split("@")[1] }))];
  // The server says the steps in English; a known provider has them in
  // i18n too, one step a line, in the reader's language.
  const steps = p.id && hasText(`provider.${p.id}`) ? t(`provider.${p.id}`).split("\n") : p.steps;
  if (p.unsupported) {
    items.push(el("p", { class: "form-error" }, steps.join(" ")));
  } else if (steps.length > 0) {
    items.push(el("ol", {}, ...steps.map((text) => el("li", {}, text))));
  } else {
    items.push(el("p", { class: "muted" }, t("wizard.usePassword")));
  }
  if (p.help_url) {
    items.push(
      el(
        "a",
        { class: "button", href: p.help_url, target: "_blank", rel: "noopener noreferrer" },
        t(p.app_password ? "wizard.makeAppPassword" : "wizard.openProvider", { name: p.name }),
      ),
    );
  }
  $("wz-provider").replaceChildren(...items);
  // The guessed servers, in grey under Advanced; sent only if typed over.
  for (const [id, key] of wizardServerFields) {
    $(id).placeholder = String(d.servers[key]);
  }
  $("wz-smtp-security").options[0].textContent = t("wizard.guess", {
    security: securityNames[d.servers.smtp_security] ?? d.servers.smtp_security,
  });
}

// The password as the provider wants it. Google shows its app passwords in
// four groups of four letters; the spaces are not part of them.
function wizardPassword() {
  const pw = $("wz-password").value;
  const id = wizard.discovery?.provider.id;
  return id === "gmail" || id === "google-workspace" ? pw.replace(/\s+/g, "") : pw;
}

// adviceFor says what to do about a failed login at one server.
function adviceFor(which, check, host) {
  const p = wizard.discovery?.provider ?? {};
  switch (check.problem) {
    case "password":
      return p.app_password
        ? t("wizard.appPasswordRefused", { host, name: p.name })
        : t("wizard.loginRefused", { host });
    case "unreachable":
      return t("wizard.unreachable", { host });
    case "security":
      return t(which === "smtp" ? "wizard.smtpSecurity" : "wizard.imapSecurity");
    default:
      return t("wizard.otherProblem", { host });
  }
}

// markCheck shows how the login at one server went: null while it runs.
function markCheck(which, check, host) {
  const li = $(`wz-${which}`);
  li.className = check === null ? "checking" : check.ok ? "ok" : "failed";
  li.querySelector(".wz-mark").textContent = check === null ? "…" : check.ok ? "✓" : "✗";
  li.querySelector(".wz-host").textContent = host;
  const advice = li.querySelector(".wz-advice");
  advice.hidden = !check || check.ok;
  if (check && !check.ok) {
    advice.replaceChildren(adviceFor(which, check, host), el("small", { class: "muted" }, check.message));
  }
}

// runCheck adds the account: the server logs in to both of its servers
// first and stores it only if both take the password.
async function runCheck() {
  const gen = wizard.gen;
  const field = (id) => $(id).value.trim();
  const port = (id) => Number($(id).value) || 0; // 0: guess
  const guess = wizard.discovery.servers;
  const imapHost = field("wz-imap-host") || guess.imap_host;
  const smtpHost = field("wz-smtp-host") || guess.smtp_host;
  showWizardStep("check");
  $("wz-next").disabled = true;
  $("wz-back").disabled = true;
  $("wz-error").hidden = true;
  markCheck("imap", null, imapHost);
  markCheck("smtp", null, smtpHost);
  try {
    const a = await send("POST", "/api/accounts", {
      email: field("wz-email"),
      password: wizardPassword(),
      name: field("wz-name"),
      username: field("wz-username"),
      imap_host: field("wz-imap-host"),
      imap_port: port("wz-imap-port"),
      smtp_host: field("wz-smtp-host"),
      smtp_port: port("wz-smtp-port"),
      smtp_security: $("wz-smtp-security").value,
    });
    if (gen !== wizard.gen) {
      return;
    }
    markCheck("imap", { ok: true }, imapHost);
    markCheck("smtp", { ok: true }, smtpHost);
    wizard.account = a;
    await reloadAccounts();
    if (gen === wizard.gen) {
      showWizardStep("done");
      $("wz-done").textContent = t("wizard.added", { email: a.email });
      wizardProgress();
    }
  } catch (err) {
    if (gen !== wizard.gen) {
      return;
    }
    if (err.body?.imap) {
      // How each server answered: a ✓ or a ✗, and what to do.
      markCheck("imap", err.body.imap, imapHost);
      markCheck("smtp", err.body.smtp, smtpHost);
      if (["unreachable", "security"].some((p) => [err.body.imap.problem, err.body.smtp.problem].includes(p))) {
        $("wz-advanced").open = true; // the fix is there, one page back
      }
    } else {
      // Not about the servers: added already, no SECRET_KEY, a bad address.
      for (const li of document.querySelectorAll(".wz-checks li")) {
        li.className = "";
        li.querySelector(".wz-mark").textContent = "";
      }
      $("wz-error").textContent = err.message;
      $("wz-error").hidden = false;
    }
    $("wz-next").disabled = false;
    $("wz-back").disabled = false;
  }
}

// wizardProgress shows how the first sync of the new account comes along:
// its mailboxes appear one after another, the inbox first.
function wizardProgress() {
  if (wizard.step !== "done" || !wizard.account) {
    return;
  }
  const boxes = state.mailboxes.filter((m) => m.account === wizard.account.id);
  const messages = boxes.reduce((sum, m) => sum + m.total, 0);
  const inboxThere = boxes.some((m) => m.role === "inbox");
  $("wz-next").disabled = !inboxThere;
  if (wizard.synced) {
    $("wz-progress").textContent = t("wizard.done", { boxes: boxes.length, n: messages });
  } else {
    $("wz-progress").textContent =
      boxes.length === 0 ? t("wizard.fetching") : t("wizard.fetchingSoFar", { boxes: boxes.length, n: messages });
  }
}

$("wizard-form").addEventListener("submit", async (event) => {
  event.preventDefault();
  const gen = wizard.gen;
  switch (wizard.step) {
    case "address": {
      const email = $("wz-email");
      if (!email.value.trim() || !email.checkValidity()) {
        email.reportValidity();
        return;
      }
      $("wz-next").disabled = true;
      try {
        const d = await api(`/api/accounts/guess?email=${encodeURIComponent(email.value.trim())}`);
        if (gen !== wizard.gen) {
          return;
        }
        wizard.discovery = d;
        drawProvider(d);
        showWizardStep("password");
        $("wz-password").focus();
      } catch (err) {
        $("wz-next").disabled = false;
        showError(err);
      }
      return;
    }
    case "password":
      if (!$("wz-password").value) {
        $("wz-password").focus();
        return;
      }
      await runCheck();
      return;
    case "check":
      await runCheck(); // Try again
      return;
    case "done": {
      const inboxOfNew = state.mailboxes.find((m) => m.account === wizard.account.id && m.role === "inbox");
      closeWizard();
      if (inboxOfNew) {
        location.hash = `#/mailbox/${inboxOfNew.id}`;
      }
    }
  }
});

$("wz-back").addEventListener("click", () => {
  const at = wizardSteps.indexOf(wizard.step);
  // From the check, back to the password: that is where every fix is.
  showWizardStep(wizardSteps[Math.max(0, wizard.step === "check" ? 1 : at - 1)]);
});
$("wz-close").addEventListener("click", closeWizard);
$("add-account").addEventListener("click", openWizard);

// --- Search ----------------------------------------------------------------------

// updateServerSearch shows the button under the search results that asks the
// mail servers: once every stored result is listed.
function updateServerSearch() {
  const button = $("server-search");
  button.hidden = state.search === null || state.nextCursor !== null || state.loadingGen !== null;
  if (!button.disabled) {
    setLabel(button, "server", t(state.serverSearched === searchKey() ? "search.serverMore" : "search.serverOlder"));
  }
}

// searchServer asks the mail servers for older messages that match, which
// stores them, and then lists the results again, with them among them.
async function searchServer() {
  const q = searchQuery();
  const key = searchKey();
  const button = $("server-search");
  button.disabled = true;
  setLabel(button, "server", t("search.serverSearching"));
  try {
    const found = await send("POST", `/api/search/server?q=${encodeURIComponent(q)}`);
    if (searchKey() !== key) {
      return; // another search by now; what was found is stored anyway
    }
    state.serverSearched = key;
    if (found.stored === 0) {
      showNotice(t("notice.serverNothing"));
      return;
    }
    showNotice(t("notice.serverFound", { n: found.stored }));
    await showSearch(state.search, state.searchIn);
  } finally {
    button.disabled = false;
    updateServerSearch();
  }
}

$("server-search").addEventListener("click", () => {
  searchServer().catch(showError);
});

let searchTimer = null;

// goSearch shows the results for what is in the search box, or, when the box
// was emptied, the list from before the search.
function goSearch() {
  clearTimeout(searchTimer);
  const q = $("search-input").value.trim();
  if (!q) {
    if (state.search !== null) {
      location.hash = state.beforeSearch ?? "#/";
    }
    return;
  }
  const hash = searchHash(q, state.searchIn);
  if (location.hash === hash) {
    return;
  }
  if (location.hash.startsWith("#/search/") || location.hash.startsWith("#/from/")) {
    // Typing on: replace the address instead of adding to the history, so
    // one Back leaves the search.
    history.replaceState(null, "", hash);
    route();
  } else {
    rememberBeforeSearch();
    location.hash = hash;
  }
}

// rememberBeforeSearch keeps the address to go back to when the search is
// emptied, unless a search is shown already.
function rememberBeforeSearch() {
  if (state.search === null) {
    state.beforeSearch = location.hash || "#/";
  }
}

// The two choices above the results: the whole message, or the sender
// only. A switch keeps the words and searches again, in place of the
// search before it in the history, as typing does.
for (const button of $("search-scope").querySelectorAll("button")) {
  button.addEventListener("click", () => {
    if (state.search === null || button.dataset.scope === state.searchIn) {
      return;
    }
    state.searchIn = button.dataset.scope;
    history.replaceState(null, "", searchHash(state.search, state.searchIn));
    route();
  });
}

// Results come as you type, after a short pause.
$("search-input").addEventListener("input", () => {
  clearTimeout(searchTimer);
  searchTimer = setTimeout(goSearch, 300);
});
$("search").addEventListener("submit", (event) => {
  event.preventDefault();
  goSearch();
});
$("search-input").addEventListener("keydown", (event) => {
  if (event.key === "Escape") {
    $("search-input").value = "";
    goSearch();
    $("search-input").blur();
  }
});
// "/" anywhere, but in a field, puts the cursor in the search box.
document.addEventListener("keydown", (event) => {
  const typing = ["INPUT", "TEXTAREA", "SELECT"].includes(document.activeElement?.tagName);
  const free = !$("app").hidden && !$("wizard").open;
  if (event.key === "/" && !typing && free && !event.ctrlKey && !event.metaKey && !event.altKey) {
    event.preventDefault();
    $("search-input").focus();
  }
});

window.addEventListener("hashchange", route);
for (const button of document.querySelectorAll(".back")) {
  button.addEventListener("click", () => {
    location.hash = listHash();
  });
}
$("more").addEventListener("click", () => {
  loadNext().catch(showError);
});

// The next page loads by itself when the end of the list comes near. The
// observer watches the Load more button, and the browser tells it when the
// button comes within 400 pixels of the visible part of the list, so the
// next messages are usually there before you reach them. At the end of what
// is stored, the same fetches older mail from the server.
new IntersectionObserver(
  (entries) => {
    if (entries.some((e) => e.isIntersecting) && hasMore()) {
      loadNext().catch(showError);
    }
  },
  { root: $("list-pane"), rootMargin: "400px" },
).observe($("more"));
$("show-images").addEventListener("click", () => {
  $("html-body").src = `/api/messages/${state.openId}/html?images=1`;
  $("images-bar").hidden = true;
});

// --- Updates -------------------------------------------------------------------
//
// For an admin: whether a newer release is out (the server asks GitHub), and
// the button that installs it. The server cannot do that itself, from
// inside its container: it asks the updater on the machine
// (scripts/install-updater.sh), which backs up, pulls the new image and
// restarts HomeMail, and says how far it got. Where there is none, the
// dialog shows the command to run instead.

let updateInfo = null; // what GET /api/update last said

async function loadUpdate(fresh = false) {
  updateInfo = await api(`/api/update${fresh ? "?fresh=1" : ""}`);
  drawUpdate();
  return updateInfo;
}

function updateRunning(u) {
  return u?.updater.installed && u.updater.state === "running";
}

// drawUpdate fills the dialog, and the badges in the menu, from updateInfo.
function drawUpdate() {
  const u = updateInfo;
  if (!u) {
    return;
  }
  $("updates-badge").hidden = !u.newer;
  $("user-dot").hidden = !u.newer;
  $("update-current").textContent = u.current;

  const latest = $("update-latest");
  if (!u.check) {
    latest.textContent = t("update.checkOff");
  } else if (u.latest) {
    latest.replaceChildren(
      `${u.latest.version} · ${dayFormat.format(new Date(u.latest.published_at))} · `,
      el("a", { href: u.latest.url, target: "_blank", rel: "noopener", "data-testid": "update-notes-link" }, t("update.notes")),
    );
  } else {
    latest.textContent = "—";
  }
  $("update-checked").textContent = u.checked_at ? t("update.checked", { ago: syncedAgo(new Date(u.checked_at)) }) : "";

  const running = updateRunning(u);
  const updater = u.updater;
  let text;
  if (running) {
    text = t(`update.step.${updater.step || "pull"}`);
  } else if (updater.state === "failed") {
    text = t("update.failed", { error: updater.error || "" });
  } else if (u.check_error && !u.latest) {
    text = t("update.checkFailed");
  } else if (u.newer) {
    text = t(updater.installed ? "update.newer" : "update.byHand", { version: u.latest.version });
  } else if (!u.check) {
    text = "";
  } else {
    text = t("update.newest");
  }
  $("update-text").textContent = text;
  $("update-text").classList.toggle("form-error", !running && updater.state === "failed");
  $("update-command").hidden = !u.newer || updater.installed;
  const start = $("update-start");
  start.hidden = !u.newer || !updater.installed || running;
  if (u.latest) {
    setLabel(start, "download", t("update.start", { version: u.latest.version }));
  }
  $("update-check").hidden = !u.check || running;
}

async function openUpdateDialog() {
  $("user-menu").hidePopover();
  drawUpdate();
  $("update-dialog").showModal();
  await loadUpdate();
}

// startUpdate asks for the update, then follows it: the server goes away
// while it restarts, and comes back as the new version, which the page
// then loads.
async function startUpdate() {
  const before = updateInfo?.current;
  const asked = Date.now();
  $("update-start").disabled = true;
  try {
    await send("POST", "/api/update");
  } finally {
    $("update-start").disabled = false;
  }
  $("update-start").hidden = true;
  $("update-check").hidden = true;
  $("update-text").textContent = t("update.step.pull");
  const until = asked + 15 * 60 * 1000;
  while (Date.now() < until) {
    await sleep(2000);
    let u;
    try {
      u = await api("/api/update");
    } catch {
      $("update-text").textContent = t("update.restarting"); // it is down for a moment
      continue;
    }
    updateInfo = u;
    if (u.current !== before) {
      $("update-text").textContent = t("update.done", { version: u.current });
      await sleep(1500);
      location.reload(); // the new version's interface
      return;
    }
    const at = u.updater.at ? Date.parse(u.updater.at) : 0;
    if (at >= asked - 5000 && ["failed", "current"].includes(u.updater.state)) {
      drawUpdate();
      if (u.updater.state === "current") {
        $("update-text").textContent = t("update.newest");
      }
      return;
    }
    drawUpdate();
  }
  $("update-text").textContent = t("update.tooLong");
}

$("updates").addEventListener("click", () => {
  openUpdateDialog().catch(showError);
});
$("update-dialog-close").addEventListener("click", () => $("update-dialog").close());
$("update-check").addEventListener("click", async () => {
  $("update-check").disabled = true;
  try {
    await loadUpdate(true);
  } catch (err) {
    showError(err);
  } finally {
    $("update-check").disabled = false;
  }
});
$("update-start").addEventListener("click", () => {
  startUpdate().catch(showError);
});

// --- Logging in ----------------------------------------------------------------

// startApp shows the mail client and loads the mail. It runs after the page
// loads with a valid session, and after each login; me is what the server
// answered with: the username, whether they are an admin, and the version
// shown in the menu. A login with a temporary password chooses a password
// of its own first.
function startApp(me) {
  if (me.must_change_password) {
    showPasswordChange(me);
    return;
  }
  const username = me.username;
  state.admin = me.admin;
  $("users-link").hidden = !me.admin;
  $("updates").hidden = !me.admin;
  if (me.admin) {
    // Only to show the badge: the server asks GitHub at most once a day.
    loadUpdate().catch(() => {});
  }
  $("password-change").hidden = true;
  $("app-version").textContent = me.version ? `Mail Dashboard ${me.version}` : "";
  state.signedOut = false;
  $("login").hidden = true;
  $("setup").hidden = true;
  $("app").hidden = false;
  $("user").textContent = username;
  state.username = username;
  clearError();
  loadAccounts()
    // Without the blocked senders the mail shows all the same.
    .then(() => Promise.all([loadMailboxes(), loadBlocked().catch(showError)]))
    .then(async () => {
      route(); // shows the mailbox and message the address names
      listen();
      linkNotifications();
      // A fresh install: no mail account yet. The wizard adds the first.
      if (state.accounts.length === 0) {
        openWizard();
        return;
      }
      // Syncs started earlier, from another tab perhaps, may still run.
      const ids = state.accounts.map((a) => a.id);
      const statuses = await refreshSyncLine();
      const running = ids.filter((_, i) => statuses[i].running);
      if (running.length > 0) {
        await followSync(syncEvents, syncEvents + running.length, running);
      }
    })
    .catch(showError);
}

// showLogin hides the mail and shows the login form. Nothing of the mail
// stays in the page: whoever sits down at the browser next sees only the
// form. On a fresh install, with no user yet, it is the setup form instead.
function showLogin() {
  if (state.signedOut) {
    return;
  }
  state.signedOut = true;
  stopListening();
  syncLine.finished.clear();
  syncLine.failed.clear();
  $("status-bar").replaceChildren();
  closeUserMenu();
  closeMessage();
  $("messages").replaceChildren();
  $("mailbox-nav").replaceChildren();
  state.mailboxes = [];
  state.blocked = [];
  for (const dialog of [$("block-dialog"), $("blocked-dialog"), $("event-dialog"), $("scope")]) {
    dialog.close();
  }
  $("event-form").reset();
  $("blocked-list").replaceChildren();
  setCalendar(false);
  cal.gen += 1; // events still on their way are not for the next user
  Object.assign(cal, { from: null, to: null, calendars: [], events: [], byDay: new Map(), day: startOfDay(new Date()), month: null, onlyDay: false });
  for (const id of ["title", "months", "grid", "list", "range", "count", "events"]) {
    document.getElementById(`calendar-${id}`).replaceChildren();
  }
  state.mailbox = null;
  state.listed = null;
  $("compose").reset();
  $("app").hidden = true;
  // Only a server that started without a user says setup is needed; if it
  // cannot be asked, the login form says what is wrong when it is used.
  api("/api/setup")
    .then((s) => s.needed)
    .catch(() => false)
    .then((needed) => (needed ? showSetupForm() : showLoginForm()));
}

function showLoginForm() {
  $("setup").hidden = true;
  $("password-change").hidden = true;
  $("login").hidden = false;
  $("login-password").value = "";
  ($("login-username").value ? $("login-password") : $("login-username")).focus();
}

function showSetupForm() {
  $("login").hidden = true;
  $("password-change").hidden = true;
  $("setup").hidden = false;
  $("setup-code").focus();
}

// The setup form creates the first user with the code from the server's
// log, and logs them in; the wizard for the first mail account follows.
$("setup").addEventListener("submit", async (event) => {
  event.preventDefault();
  const error = (text) => {
    $("setup-error").textContent = text;
    $("setup-error").hidden = false;
  };
  $("setup-error").hidden = true;
  if ($("setup-password").value !== $("setup-repeat").value) {
    error(t("setup.differ"));
    $("setup-repeat").select();
    return;
  }
  const fieldset = $("setup").querySelector("fieldset");
  fieldset.disabled = true;
  try {
    const me = await send("POST", "/api/setup", {
      code: $("setup-code").value,
      username: $("setup-username").value,
      password: $("setup-password").value,
    });
    $("setup").reset(); // the password is not kept in the page
    startApp(me);
  } catch (err) {
    if (err.status === 409) {
      // Someone made the user meanwhile (another browser, or passwd).
      $("setup").reset();
      showLoginForm();
      $("login-error").textContent = t("login.userExists");
      $("login-error").hidden = false;
      return;
    }
    error(err.message);
    (err.status === 401 ? $("setup-code") : $("setup-username")).select();
  } finally {
    fieldset.disabled = false;
  }
});

$("login").addEventListener("submit", async (event) => {
  event.preventDefault();
  const fieldset = $("login").querySelector("fieldset");
  fieldset.disabled = true;
  $("login-error").hidden = true;
  try {
    const me = await send("POST", "/api/login", {
      username: $("login-username").value,
      password: $("login-password").value,
    });
    $("login-password").value = ""; // not kept in the page longer than needed
    startApp(me);
  } catch (err) {
    $("login-error").textContent = err.message;
    $("login-error").hidden = false;
    $("login-password").select();
  } finally {
    fieldset.disabled = false;
  }
});

$("logout").addEventListener("click", async () => {
  try {
    await send("POST", "/api/logout");
  } catch (err) {
    showError(err);
    return;
  }
  showLogin();
  forgetNotifications();
});

// Log out on every device: for a lost phone, or a login on a computer that
// was not one's own. Every session ends, this one too.
$("logout-everywhere").addEventListener("click", async () => {
  const sure = await ask({
    title: t("menu.logoutEverywhere"),
    text: t("confirm.logoutEverywhere"),
    ok: t("menu.logoutEverywhere"),
    okIcon: "logout",
  });
  if (!sure) {
    return;
  }
  try {
    await send("POST", "/api/logout/everywhere");
  } catch (err) {
    showError(err);
    return;
  }
  showLogin();
  forgetNotifications();
});

// --- The installed app -----------------------------------------------------------

// The service worker (sw.js) keeps the interface, so the app opens also
// without a connection. Browsers allow one only over https or on localhost;
// elsewhere this does nothing and the page works as before.
if ("serviceWorker" in navigator && window.isSecureContext) {
  navigator.serviceWorker.register("/sw.js").catch(() => {});
}

// Chrome and Edge offer to install the page as an app, with this event; it
// is kept for Install as an app in the menu. Safari has no such event:
// there it is Share, Add to Home Screen.
let installPrompt = null;
window.addEventListener("beforeinstallprompt", (event) => {
  event.preventDefault(); // no banner of the browser's own; the menu has it
  installPrompt = event;
  $("install").hidden = false;
});
$("install").addEventListener("click", async () => {
  closeUserMenu();
  if (!installPrompt) {
    return;
  }
  installPrompt.prompt();
  await installPrompt.userChoice;
  installPrompt = null; // it can be used once
  $("install").hidden = true;
});
window.addEventListener("appinstalled", () => {
  $("install").hidden = true;
});

// --- Notifications of new mail ------------------------------------------------------

// A browser can be told about new mail also when no page of the app is open.
// It subscribes at its push service (Google's for Chrome, Mozilla's for
// Firefox, Apple's for Safari) and gives the server the address it got there;
// after a sync that brought new mail the server sends a push to it, and the
// service worker (sw.js) shows it. Browsers allow it only over https or on
// localhost, and Safari on an iPhone only in the app added to the Home
// Screen; elsewhere the menu does not offer it.
const canNotify =
  window.isSecureContext && "serviceWorker" in navigator && "PushManager" in window && "Notification" in window;
let notifying = false; // this browser is subscribed

// fromBase64url turns the server's key into bytes, as subscribe wants it.
function fromBase64url(text) {
  return Uint8Array.from(atob(text.replaceAll("-", "+").replaceAll("_", "/")), (c) => c.charCodeAt(0));
}

// sameKey reports whether a subscription was made with the server's key. A
// new database makes a new key, and pushes for the old one are refused.
function sameKey(sub, key) {
  const had = sub.options?.applicationServerKey;
  if (!had) {
    return true; // the browser does not say
  }
  const a = new Uint8Array(had);
  const b = fromBase64url(key);
  return a.length === b.length && a.every((x, i) => x === b[i]);
}

// showNotifications shows in the menu whether notifications are on, and
// returns the browser's subscription, or null.
async function showNotifications() {
  const reg = await navigator.serviceWorker.ready;
  const sub = Notification.permission === "granted" ? await reg.pushManager.getSubscription() : null;
  notifying = sub !== null;
  $("notifications-status").textContent = t(
    notifying ? "notifications.on" : Notification.permission === "denied" ? "notifications.blocked" : "notifications.off",
  );
  $("notifications").hidden = false;
  return sub;
}

// linkNotifications runs after every login. A browser that has them on
// tells the server again, for this login: the last one may have run out,
// or been ended from another device, and with it the notifications.
async function linkNotifications() {
  if (!canNotify) {
    return;
  }
  try {
    const sub = await showNotifications();
    if (!sub) {
      return;
    }
    const { key } = await api("/api/push/key");
    if (!sameKey(sub, key)) {
      await sub.unsubscribe();
      await showNotifications();
      return;
    }
    await send("PUT", "/api/push/subscription", sub.toJSON());
  } catch {
    // Not worth an error over the mail; the menu still says how it is.
  }
}

// turnOnNotifications asks the browser's permission, subscribes and gives
// the server the subscription, which sends a test notification at once.
async function turnOnNotifications() {
  // First, while the click still counts: browsers ask only right after one.
  const permission = await Notification.requestPermission();
  if (permission !== "granted") {
    throw new Error(t("notifications.denied"));
  }
  const { key } = await api("/api/push/key");
  const reg = await navigator.serviceWorker.ready;
  let sub = await reg.pushManager.getSubscription();
  if (sub && !sameKey(sub, key)) {
    await sub.unsubscribe();
    sub = null;
  }
  // userVisibleOnly: every push shows a notification; browsers require it.
  sub ??= await reg.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: fromBase64url(key) });
  try {
    await send("PUT", "/api/push/subscription", { ...sub.toJSON(), test: true });
  } catch (err) {
    await sub.unsubscribe().catch(() => {});
    throw err;
  }
}

async function turnOffNotifications() {
  await send("DELETE", "/api/push/subscription");
  await forgetNotifications();
}

// forgetNotifications ends this browser's subscription. After logging out
// nothing of the mail shows here, notifications included; the server has
// already dropped it with the login.
async function forgetNotifications() {
  if (!canNotify) {
    return;
  }
  const reg = await navigator.serviceWorker.ready;
  const sub = await reg.pushManager.getSubscription();
  await sub?.unsubscribe().catch(() => {});
  await showNotifications();
}

$("notifications").addEventListener("click", async () => {
  closeUserMenu();
  try {
    if (notifying) {
      await turnOffNotifications();
      showNotice(t("notice.notificationsOff"));
    } else {
      await turnOnNotifications();
      showNotice(t("notice.notificationsOn"));
    }
  } catch (err) {
    showError(err);
  }
  await showNotifications().catch(() => {});
});

if (canNotify) {
  // A click on a notification, with the app open already: the service
  // worker says which message to show.
  navigator.serviceWorker.addEventListener("message", (event) => {
    const where = event.data?.open;
    if (typeof where === "string" && where.startsWith("#/")) {
      location.hash = where;
    }
  });
  // Opening the app is seeing the new mail: its notifications go.
  const clearNotifications = () => {
    if (document.visibilityState === "visible") {
      navigator.serviceWorker.ready
        .then((reg) => reg.getNotifications())
        .then((list) => list.forEach((n) => n.close()))
        .catch(() => {});
    }
  };
  document.addEventListener("visibilitychange", clearNotifications);
  clearNotifications();
}

// --- Passwords and users --------------------------------------------------------
//
// Each user has mail of their own. The admin adds users on the Users page;
// each gets a temporary password, shown once, which they replace at their
// first login with the form below. Anyone changes their own password from
// the menu.

// showPasswordChange shows, instead of the mail, the form for a password of
// one's own after a login with a temporary one.
function showPasswordChange(me) {
  $("login").hidden = true;
  $("setup").hidden = true;
  $("app").hidden = true;
  $("password-change").reset();
  $("password-change-username").value = me.username; // for the password manager
  $("password-change-error").hidden = true;
  $("password-change").hidden = false;
  $("password-change-new").focus();
}

$("password-change").addEventListener("submit", async (event) => {
  event.preventDefault();
  const error = (text) => {
    $("password-change-error").textContent = text;
    $("password-change-error").hidden = false;
  };
  $("password-change-error").hidden = true;
  if ($("password-change-new").value !== $("password-change-repeat").value) {
    error(t("setup.differ"));
    $("password-change-repeat").select();
    return;
  }
  const fieldset = $("password-change").querySelector("fieldset");
  fieldset.disabled = true;
  try {
    const me = await send("PUT", "/api/me/password", { new: $("password-change-new").value });
    $("password-change").reset(); // the password is not kept in the page
    startApp(me);
  } catch (err) {
    error(err.message);
    $("password-change-new").select();
  } finally {
    fieldset.disabled = false;
  }
});

$("password-change-logout").addEventListener("click", async () => {
  await send("POST", "/api/logout").catch(() => {});
  $("password-change").reset();
  state.signedOut = true;
  showLoginForm();
});

// The menu's Change password: the current one, then the new one twice.
$("change-password").addEventListener("click", () => {
  closeUserMenu();
  $("password-form").reset();
  $("password-form-username").value = state.username;
  $("password-error").hidden = true;
  $("password-dialog").showModal();
  $("password-current").focus();
});

function closePasswordDialog() {
  $("password-dialog").close();
  $("password-form").reset();
}

$("password-cancel").addEventListener("click", closePasswordDialog);
$("password-dialog-close").addEventListener("click", closePasswordDialog);
$("password-dialog").addEventListener("close", () => $("password-form").reset()); // also after Escape

$("password-form").addEventListener("submit", async (event) => {
  event.preventDefault();
  const error = (text) => {
    $("password-error").textContent = text;
    $("password-error").hidden = false;
  };
  $("password-error").hidden = true;
  if ($("password-new").value !== $("password-repeat").value) {
    error(t("setup.differ"));
    $("password-repeat").select();
    return;
  }
  try {
    await send("PUT", "/api/me/password", { current: $("password-current").value, new: $("password-new").value });
  } catch (err) {
    error(err.message);
    (err.body?.code === "wrong_password" ? $("password-current") : $("password-new")).select();
    return;
  }
  closePasswordDialog();
  showNotice(t("password.changed"));
});

// drawUsers fills the Users page with every user, the oldest first.
async function drawUsers() {
  const { users } = await api("/api/users");
  if (state.page !== "users") {
    return; // left the page meanwhile
  }
  $("user-list").replaceChildren(...users.map(userCard));
}

function userCard(u) {
  const own = u.username === state.username;
  const tags = [];
  if (u.admin) {
    tags.push(el("span", { class: "tag" }, t("users.admin")));
  }
  if (own) {
    tags.push(el("span", { class: "tag" }, t("users.you")));
  }
  if (u.must_change_password) {
    tags.push(el("span", { class: "tag", title: t("users.waitingTitle") }, t("users.waiting")));
  }
  const details = `${t("users.accounts", { n: u.accounts })} · ${t("users.since", { date: dayFormat.format(new Date(u.created_at)) })}`;
  const card = el(
    "li",
    { class: "account-card", "data-testid": "user-card", "data-username": u.username },
    el("div", { class: "account-info" }, el("strong", { class: "user-name" }, u.username, ...tags), el("span", { class: "muted" }, details)),
    // The admin's own password is changed from the menu, and they stay.
    own
      ? ""
      : el(
          "div",
          { class: "user-actions" },
          el("button", { type: "button", "data-testid": "user-reset-password-button", onclick: () => resetPassword(u).catch(showError) }, icon("key"), " ", t("users.reset")),
          el("button", { type: "button", "data-testid": "user-remove-button", onclick: () => removeUser(u).catch(showError) }, icon("trash"), " ", t("users.remove")),
        ),
  );
  return card;
}

// showTemporaryPassword shows a password the server made for a user, the
// only time it is said.
function showTemporaryPassword(made) {
  $("user-password-for").textContent = t("users.password", { name: made.user.username });
  $("user-password-text").textContent = made.password;
  $("user-password-hint").textContent = t("users.passwordHint", { name: made.user.username });
  $("user-password").hidden = false;
  $("user-password").scrollIntoView({ block: "nearest" });
}

function hideTemporaryPassword() {
  $("user-password").hidden = true;
  $("user-password-text").textContent = "";
}

$("user-password-copy").addEventListener("click", async () => {
  try {
    await navigator.clipboard.writeText($("user-password-text").textContent);
    showNotice(t("users.copied"));
  } catch {
    // No clipboard here (a page over plain HTTP from another device):
    // the password is selected, for the keyboard's copy.
    getSelection().selectAllChildren($("user-password-text"));
  }
});

$("add-user").addEventListener("submit", async (event) => {
  event.preventDefault();
  const fieldset = $("add-user");
  const button = fieldset.querySelector('button[type="submit"]');
  button.disabled = true;
  try {
    const made = await send("POST", "/api/users", { username: $("add-user-name").value });
    $("add-user").reset();
    showTemporaryPassword(made);
    await drawUsers();
  } catch (err) {
    showError(err);
    $("add-user-name").select();
  } finally {
    button.disabled = false;
  }
});

async function resetPassword(u) {
  const [question, ...meaning] = t("confirm.resetPassword", { name: u.username }).split("\n\n");
  const sure = await ask({ title: question, text: meaning.join("\n\n"), ok: t("users.reset"), okIcon: "key" });
  if (!sure) {
    return;
  }
  const made = await send("POST", `/api/users/${u.id}/password`);
  showTemporaryPassword(made);
  await drawUsers();
}

async function removeUser(u) {
  const [question, ...meaning] = t("confirm.removeUser", { name: u.username }).split("\n\n");
  const sure = await ask({ title: question, text: meaning.join("\n\n"), ok: t("users.remove"), okIcon: "trash", danger: true });
  if (!sure) {
    return;
  }
  await send("DELETE", `/api/users/${u.id}`);
  hideTemporaryPassword();
  await drawUsers();
  showNotice(t("notice.userRemoved", { name: u.username }));
}

// On load: is this browser logged in? /api/me answers with the user, or 401,
// which shows the form through api.
api("/api/me")
  .then((me) => startApp(me))
  .catch((err) => {
    if (err.status !== 401) {
      // The server did not answer properly; say so on the form.
      showLogin();
      $("login-error").textContent = err.message;
      $("login-error").hidden = false;
    }
  });
