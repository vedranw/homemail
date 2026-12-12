// The words of the interface, in the reader's language.
//
// Every text the interface shows has a key, such as "msg.reply". The texts
// of a language are in i18n/<code>.json, one file per language, so a new
// language is a new file and needs no code. English is complete and is the
// fallback: a key another language lacks shows in English.
//
// A text may hold {placeholders}, filled in with t("key", { name: ... }).
// A text that depends on a count is an object with a form per plural
// category, such as { "one": "{n} message", "other": "{n} messages" }; the
// browser's Intl.PluralRules knows which category a number takes in which
// language (French says "0 message", English "0 messages").
//
// In index.html an element says what it shows with data-i18n="key" (its
// text), data-i18n-placeholder, data-i18n-title or data-i18n-label (its
// aria-label). The English stays in the HTML too, so the file reads well.

// The languages there is a file for, and the name each has in itself.
export const languages = ["en", "de", "fr", "es", "hr"];
export const languageNames = { en: "English", de: "Deutsch", fr: "Français", es: "Español", hr: "Hrvatski" };

const fallback = "en";
let lang = fallback;
let locale = fallback;
let words = {}; // the chosen language
let english = {}; // for keys the chosen language lacks
let plurals = new Intl.PluralRules(fallback);

// language is the code of the language shown, such as "en".
export function language() {
  return lang;
}

// dateLocale is what dates and numbers are written in: the browser's own
// variant of the chosen language when it has one (en-GB writes 14:05 where
// en-US writes 2:05 PM), else the language itself.
export function dateLocale() {
  return locale;
}

// chooseLanguage picks the language: the one chosen in this browser, else
// the first of the browser's languages there is a file for, else English.
function chooseLanguage() {
  let saved = null;
  try {
    saved = localStorage.getItem("language");
  } catch {
    // Storage is blocked (some private windows): go by the browser.
  }
  if (languages.includes(saved)) {
    return saved;
  }
  for (const tag of navigator.languages ?? [navigator.language]) {
    const code = tag.toLowerCase().split("-")[0];
    if (languages.includes(code)) {
      return code;
    }
  }
  return fallback;
}

// setLanguage remembers the chosen language in this browser. The page has
// to load again to show it.
export function setLanguage(code) {
  try {
    localStorage.setItem("language", code);
  } catch {
    // Storage is blocked: the choice lasts until the page is closed, at most.
  }
}

// loadLanguage fetches the texts of the chosen language, and English for
// what they lack. It runs once, before the interface draws anything.
export async function loadLanguage() {
  lang = chooseLanguage();
  locale = (navigator.languages ?? []).find((tag) => tag.toLowerCase().split("-")[0] === lang) ?? lang;
  const get = (code) =>
    fetch(`/i18n/${code}.json`)
      .then((res) => (res.ok ? res.json() : {}))
      .catch(() => ({}));
  [english, words] = await Promise.all([get(fallback), lang === fallback ? null : get(lang)]);
  words ??= english;
  plurals = new Intl.PluralRules(lang);
  document.documentElement.lang = lang;
}

// hasText reports whether there is a text for key, in English at least.
export function hasText(key) {
  return key in words || key in english;
}

// text finds the text of key, in the form for count when it has several.
function text(key, count) {
  let value = words[key] ?? english[key];
  if (value === undefined) {
    console.warn(`i18n: no text for "${key}"`);
    return key;
  }
  if (typeof value === "object") {
    value = value[plurals.select(count ?? 0)] ?? value.other;
  }
  return value;
}

// t returns the text of key with its {placeholders} filled in from vars.
// vars.n, if a number, also picks the plural form.
export function t(key, vars = {}) {
  return text(key, vars.n).replace(/\{(\w+)\}/g, (whole, name) => (name in vars ? String(vars[name]) : whole));
}

// tNodes is t for texts with elements in them: it returns the pieces, for
// append() or replaceChildren(), so a placeholder can be an element, such
// as the number in bold of "You have <strong>3</strong> new emails". count
// picks the plural form.
export function tNodes(key, vars = {}, count = vars.n) {
  return text(key, count)
    .split(/(\{\w+\})/)
    .filter((piece) => piece !== "")
    .map((piece) => {
      const name = piece.match(/^\{(\w+)\}$/)?.[1];
      return name !== undefined && name in vars ? vars[name] : piece;
    });
}

// translatePage writes the texts into the elements that name a key.
export function translatePage(root = document) {
  for (const node of root.querySelectorAll("[data-i18n]")) {
    node.textContent = t(node.dataset.i18n);
  }
  for (const node of root.querySelectorAll("[data-i18n-placeholder]")) {
    node.placeholder = t(node.dataset.i18nPlaceholder);
  }
  for (const node of root.querySelectorAll("[data-i18n-title]")) {
    node.title = t(node.dataset.i18nTitle);
  }
  for (const node of root.querySelectorAll("[data-i18n-label]")) {
    node.setAttribute("aria-label", t(node.dataset.i18nLabel));
  }
}
