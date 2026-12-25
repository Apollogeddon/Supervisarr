// Keeps the page current. It waits while the page is hidden or something on it has the focus, so
// nothing moves under the reader's hands.
const main = document.getElementById("main");
const busy = () => document.hidden || main.querySelector("details[open]") || main.contains(document.activeElement) || !getSelection().isCollapsed;

// Shows a page's new content, with each shelf still scrolled to where it was.
function show(next) {
  const name = (shelf) => shelf.closest("section").querySelector("h2").textContent;
  const at = new Map([...main.querySelectorAll(".shelf")].map((shelf) => [name(shelf), shelf.scrollLeft]));
  const now = [...main.children], then = [...next.children];
  if (now.length !== then.length) main.replaceChildren(...then);
  // Only what changed, so that posters don't flicker.
  else now.forEach((el, i) => el.outerHTML === then[i].outerHTML || el.replaceWith(then[i]));
  for (const shelf of main.querySelectorAll(".shelf")) shelf.scrollLeft = at.get(name(shelf)) ?? 0;
}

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
    show(next);
  } catch {
    // supervisarr is restarting; the next try finds it.
  }
}

setInterval(refresh, 60_000);
document.addEventListener("visibilitychange", refresh);

// A click elsewhere or Escape closes what a button on a title's page opened.
document.addEventListener("click", (event) => {
  const open = main.querySelector(".swap[open]");
  if (open && !open.contains(event.target)) open.open = false;
});
document.addEventListener("keydown", (event) => {
  const open = main.querySelector(".swap[open]");
  if (!open || event.key !== "Escape") return;
  open.open = false;
  open.querySelector("summary").focus();
});

// Answers a suggestion without loading the page again, which would lose the reader's place.
const toast = document.createElement("p");
toast.className = "toast";
toast.setAttribute("role", "status");
document.body.append(toast);
let hide;
function say(text) {
  toast.textContent = text;
  clearTimeout(hide);
  hide = setTimeout(() => { toast.textContent = ""; }, 6000);
}

main.addEventListener("submit", async (event) => {
  const form = event.target, button = event.submitter;
  if (!form.matches(".answers")) return;
  event.preventDefault();
  if (form.ariaBusy) return;
  form.ariaBusy = "true";
  const card = form.closest("li"), shelf = card.parentElement;
  const heading = shelf.closest("section").querySelector("h2").textContent, place = [...shelf.children].indexOf(card);
  try {
    const res = await fetch(form.action, { method: "POST", body: new URLSearchParams(new FormData(form, button)) });
    const text = await res.text();
    if (!res.ok) return say(text);
    const next = new DOMParser().parseFromString(text, "text/html").getElementById("main");
    if (!next) return location.reload(); // logged out
    const notice = next.querySelector(".alert-ok");
    say(notice.textContent);
    notice.remove();
    show(next);
    // The keyboard stays where it was, on the title that moved up.
    const same = [...main.querySelectorAll("section")].find((s) => s.querySelector("h2").textContent === heading);
    const cards = same?.querySelectorAll(".shelf > li") ?? [];
    cards[Math.min(place, cards.length - 1)]?.querySelector(`[value="${button.value}"]`).focus({ preventScroll: true });
  } catch {
    say("supervisarr didn't answer. Try again in a moment.");
  } finally {
    form.ariaBusy = null;
  }
});
