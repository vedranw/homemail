// Applies the theme chosen in the Theme menu (saved in this browser) before
// the page is drawn, so it never flashes in the wrong colours first.
//
// It is a plain script, not a module, loaded in <head>: the browser stops and
// runs it before showing anything. app.js, a module, only runs once the page
// is parsed, which would be too late. The Content-Security-Policy forbids
// inline scripts, so this lives in its own small file.
try {
  const theme = localStorage.getItem("theme");
  if (theme === "light" || theme === "dark") {
    document.documentElement.dataset.theme = theme;
    // The bar above an installed app follows the chosen theme too, not the
    // system's. Both theme-color tags say the one colour.
    const color = theme === "dark" ? "#060a13" : "#e7e2d7";
    for (const meta of document.querySelectorAll('meta[name="theme-color"]')) {
      meta.content = color;
    }
  }
} catch {
  // Storage is blocked (some private windows): follow the system setting.
}
