// Keeps the page current. It waits while the page is hidden or something on it has the focus, so
// nothing moves under the reader's hands.
const main = document.getElementById("main");
const busy = () => document.hidden || main.querySelector("details[open]") || main.contains(document.activeElement) || !getSelection().isCollapsed;

async function refresh() {
  if (busy()) return;
  try {
    const page = new URL(location.href);
    page.searchParams.delete("done"); // what a button said has been read by now
    const res = await fetch(page);
    if (res.redirected) return location.reload(); // logged out
    if (!res.ok) return;
    const next = new DOMParser().parseFromString(await res.text(), "text/html").getElementById("main");
    if (!next || busy()) return;
    const now = [...main.children], then = [...next.children];
    if (now.length !== then.length) return main.replaceChildren(...then);
    // Only what changed, so that posters don't flicker.
    now.forEach((el, i) => el.outerHTML === then[i].outerHTML || el.replaceWith(then[i]));
  } catch {
    // supervisarr is restarting; the next try finds it.
  }
}

setInterval(refresh, 60_000);
document.addEventListener("visibilitychange", refresh);
