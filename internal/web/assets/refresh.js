// Keeps the page current. It waits while the page is hidden or something on it has the focus, so
// nothing moves under the reader's hands. What a reader just opened keeps the focus, and is let through.
const main = document.getElementById("main");
const busy = () => document.hidden || document.querySelector("dialog[open], .selecting") || main.contains(document.activeElement) && !document.activeElement.matches("summary") || !getSelection().isCollapsed;

// What a list on the page is called, without how many it has.
const name = (list) => list.closest("section").querySelector("h2").firstChild.textContent.trim();

// Shows a page's new content, with each shelf still scrolled to where it was.
function show(next) {
  const at = new Map([...main.querySelectorAll(".shelf")].map((shelf) => [name(shelf), shelf.scrollLeft]));
  // What was found online stays, as looking again takes a while and asks Radarr and Sonarr to.
  const found = main.querySelector("#new[data-from]"), again = next.querySelector("#new");
  if (found && found.dataset.from === again?.dataset.from) again.replaceWith(found.cloneNode(true));
  // What the reader opened stays open.
  const open = new Set([...main.querySelectorAll("details[open]")].map((el) => el.dataset.key));
  for (const el of next.querySelectorAll("details")) el.open = open.has(el.dataset.key);
  const reading = document.activeElement.closest("main details")?.dataset.key;
  const now = [...main.children], then = [...next.children];
  if (now.length !== then.length) main.replaceChildren(...then);
  // Only what changed, so that posters don't flicker.
  else now.forEach((el, i) => el.outerHTML === then[i].outerHTML || el.replaceWith(then[i]));
  if (reading && !main.contains(document.activeElement)) {
    main.querySelector(`details[data-key="${CSS.escape(reading)}"] > summary`)?.focus({ preventScroll: true });
  }
  for (const shelf of main.querySelectorAll(".shelf")) shelf.scrollLeft = at.get(name(shelf)) ?? 0;
}

async function refresh() {
  if (busy() || /^\/(new|logs|setup)(\/|$)/.test(location.pathname)) return; // would search again, logs.js has it, or would undo what was picked
  try {
    const page = new URL(location.href);
    for (const said of ["done", "new", "on"]) page.searchParams.delete(said); // it has been read by now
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

// Loads what a search finds beyond the user's own titles, which takes longer than the page.
async function findNew() {
  const from = main.querySelector("#new[data-from]")?.dataset.from;
  if (!from) return;
  // Looked up each time, as a refresh may put a copy in its place meanwhile.
  const part = (name) => main.querySelector(`#new ${name}`);
  part(".none").textContent = "Looking…";
  try {
    const res = await fetch(from);
    if (res.redirected) return location.reload(); // logged out
    const next = new DOMParser().parseFromString(await res.text(), "text/html").getElementById("new");
    if (!next) throw new Error(res.statusText);
    const [header, ...found] = next.children;
    part(".none").replaceWith(...found);
    // The count is announced only if the element was there before.
    part("[role=status]").textContent = header.querySelector(".quiet").textContent;
    main.querySelector("#new").dataset.found = "";
  } catch {
    part(".none").textContent = "supervisarr didn't answer. Reload the page to try again.";
    part(".none").setAttribute("role", "alert");
  }
}
findNew();

// Adds more posters under the ones there are. Without this the link opens a longer page.
main.addEventListener("click", async (event) => {
  const link = event.target.closest("[data-more]");
  if (!link || event.ctrlKey || event.metaKey || event.shiftKey) return;
  event.preventDefault();
  if (link.ariaBusy) return;
  link.ariaBusy = "true";
  try {
    const res = await fetch(link.href);
    if (res.redirected) return location.reload(); // logged out
    const next = new DOMParser().parseFromString(await res.text(), "text/html").getElementById("main");
    const grid = main.querySelector(".grid"), more = [...next.querySelectorAll(".grid > li")].slice(grid.children.length);
    grid.append(...more);
    history.replaceState(null, "", link.href); // which a refresh asks for from now on
    more.find((el) => el.querySelector("a"))?.querySelector("a").focus({ preventScroll: true });
    const then = next.querySelector("[data-more]");
    if (then) link.href = then.href;
    else link.parentElement.remove();
  } catch {
    location.href = link.href;
  } finally {
    link.ariaBusy = null;
  }
});

// A link that leads to the search box is there to type in it.
if (location.hash === "#find") document.getElementById("find")?.focus();

setInterval(refresh, 60_000);
document.addEventListener("visibilitychange", refresh);

// Opens what a button asks first. The close button, a click beside it and Escape all put it away.
main.addEventListener("click", (event) => {
  const opener = event.target.closest("[data-opens]");
  if (opener) {
    const dialog = document.getElementById(opener.dataset.opens);
    // Every episode shares one dialog, and so does every season.
    const { name, episode, season, adds, scope } = opener.dataset;
    if (name) dialog.querySelector(".asks").textContent = name;
    if (dialog.id === "episode") about(dialog, opener.dataset);
    if (dialog.id === "erase" && dialog.querySelector("form.erase")) {
      dialog.querySelector("form").reset();
      erases(dialog.querySelector("form"));
    }
    if (season) dialog.querySelector("[name=season]").value = season;
    if (adds) dialog.querySelector(".adds").textContent = adds;
    for (const one of dialog.querySelectorAll("[data-for]")) {
      [one.hidden, one.dataset.episode] = [!(one.dataset.for in opener.dataset), episode];
      if (!one.matches("form")) continue;
      one.reset();
      one.querySelector("[name=episode]").value = episode;
    }
    if (dialog.id === "swap") {
      opener.closest("dialog")?.close();
      first ??= dialog.querySelector(".offer").cloneNode(true);
      dialog.querySelector(".offer").replaceWith(first.cloneNode(true));
      // It's also for a download, which has other copies of its own.
      const title = dialog.querySelector("#swap-title");
      dialog.dataset.own ??= dialog.dataset.from;
      dialog.dataset.named ??= title.textContent;
      dialog.dataset.from = opener.dataset.from ?? dialog.dataset.own;
      title.textContent = opener.dataset.title ?? dialog.dataset.named;
      offer(dialog, new URLSearchParams(episode ? { episode } : scope ? { scope } : {}));
    }
    return dialog.showModal();
  }
  if (event.target.matches("dialog") || event.target.closest(".modal-close, .modal-close-too")) event.target.closest("dialog").close();
});

// A menu closes like any other: on Escape, or a click beside it. Not while a dialog is on top, which goes back to it.
const menu = () => main.querySelector(".menu[open]");
document.addEventListener("click", (event) => {
  const open = menu();
  if (open && !open.contains(event.target) && !event.target.closest("dialog")) open.open = false;
});
document.addEventListener("keydown", (event) => {
  const open = menu();
  if (event.key !== "Escape" || !open || document.querySelector("dialog[open]")) return;
  open.open = false;
  open.querySelector("summary").focus();
});

// Says what an episode is about, and what can be done with it.
async function about(dialog, { episode, about, blank = "" }) {
  const info = () => dialog.querySelector(".episode-info");
  dialog.dataset.episode = episode;
  dialog.querySelector(".about").textContent = about;
  const warning = dialog.querySelector(".blank");
  warning.hidden = !blank;
  warning.querySelector("span").textContent = blank;
  const swap = dialog.querySelector('[data-opens="swap"][data-for="swaps"]');
  swap?.classList.toggle("btn-primary", blank !== "");
  swap?.classList.toggle("btn-secondary", blank === "");
  info().textContent = "Loading…";
  let next;
  try {
    const res = await fetch(`${dialog.dataset.from}/${episode}`);
    if (res.redirected) return location.reload(); // logged out
    next = new DOMParser().parseFromString(await res.text(), "text/html").querySelector(".episode-info");
  } catch { /* it says so below */ }
  if (dialog.dataset.episode !== episode) return;
  if (next) info().replaceChildren(...next.childNodes);
  else info().textContent = "supervisarr didn't answer. Close this and try again in a moment.";
}

// A size as the page has it.
const size = (bytes) => bytes < 1 ? "" : `${bytes >= 1e10 ? Math.round(bytes / 1e9) : Math.round(bytes / 1e8) / 10} GB`;

// Several episodes at once. Each square says which file it has, and how much that takes.
const squares = () => [...main.querySelectorAll(".season li[data-id]")];
const withFile = (all) => all.filter((li) => li.dataset.file);
const count = (n, what) => `${n} ${what}${n === 1 ? "" : "s"}`;
const listed = (all) => all.length < 2 ? all.join("") : `${all.slice(0, -1).join(", ")} and ${all.at(-1)}`;
// Some files have more than one episode.
const bytesOf = (all) => [...new Map(withFile(all).map((li) => [li.dataset.file, Number(li.dataset.bytes)])).values()].reduce((sum, n) => sum + n, 0);
// A download is only deleted once nothing uses any of it.
const staysFor = (all) => {
  const rest = new Set(withFile(squares()).filter((li) => !all.includes(li)).map((li) => li.dataset.share));
  return all.some((li) => li.dataset.share && rest.has(li.dataset.share)) ? " (some only free once the rest of the download goes)" : "";
};

// Names episodes, such as S01 E01 to E03 and all of season 2.
function named(all, of) {
  const two = (n) => String(n).padStart(2, "0"), out = [];
  let last;
  for (const season of new Set(all.map((li) => li.dataset.season))) {
    const there = of.filter((li) => li.dataset.season === season), at = all.filter((li) => li.dataset.season === season);
    if (there.length > 1 && at.length === there.length) {
      out.push(`all of season ${season}`);
      continue;
    }
    const number = (li) => Number(li.textContent.match(/\d+/)[0]);
    for (let i = 0; i < at.length; i++) {
      const from = i;
      while (there.indexOf(at[i + 1]) === there.indexOf(at[i]) + 1) i++;
      const S = last === season ? "" : `S${two(season)} `;
      last = season;
      if (i > from + 1) out.push(`${S}E${two(number(at[from]))} to E${two(number(at[i]))}`);
      else for (let k = from; k <= i; k++) out.push(`${k > from ? "" : S}E${two(number(at[k]))}`);
    }
  }
  return out.length > 6 ? `${count(all.length, "episode")} of ${count(new Set(all.map((li) => li.dataset.season)).size, "season")}` : listed(out);
}

const picked = () => squares().filter((li) => li.classList.contains("picked"));
function pick(li, on) {
  li.classList.toggle("picked", on);
  li.querySelector("button")?.setAttribute("aria-pressed", on);
}

function tally() {
  const form = main.querySelector(".selected"), all = picked(), files = withFile(all), here = withFile(squares());
  for (const season of main.querySelectorAll(".season")) {
    const box = season.querySelector("h3 input"), of = season.querySelectorAll("li[data-id]").length, on = season.querySelectorAll("li.picked").length;
    if (box) [box.checked, box.indeterminate, box.disabled] = [of > 0 && on === of, on > 0 && on < of, of === 0];
  }
  const { title, leaves } = form.dataset, streams = "streams" in form.dataset, much = streams ? "" : size(bytesOf(files));
  form.querySelector("b").textContent = all.length ? count(all.length, "episode") : "Pick some episodes";
  form.querySelector("small").textContent = much;
  form.querySelector("[name=episodes]").value = all.map((li) => li.dataset.id).join();
  const [mark, remove] = form.querySelectorAll("button"), seen = all.length > 0 && all.every((li) => "seen" in li.dataset);
  mark.disabled = all.length === 0;
  mark.formAction = seen ? "/unwatched" : "/watched";
  mark.querySelector("span").textContent = seen ? "Unwatch" : "Watched";
  mark.dataset.asks = `Mark ${count(all.length, "episode")} of ${title} as ${seen ? "unwatched" : "watched"}?`;
  mark.dataset.tells = seen ? "What you deleted stays deleted, and Plex is told too." : `${streams ? "They won't be fetched again. " : ""}Nothing is deleted, and Plex is told too.`;
  if (!remove) return;
  const every = files.length === here.length && !("specials" in form.dataset);
  form.querySelector("[name=all]").value = every ? "yes" : "";
  remove.disabled = files.length === 0;
  remove.dataset.asks = `Remove ${count(files.length, "episode")} of ${title}?`;
  remove.dataset.tells = `Deletes ${named(files, here)}${much && `, ${much}${staysFor(files)}`}. ${every && leaves ? `It leaves ${leaves} too.` : "They won't be fetched again."} This can't be undone.`;
}

function selecting(on) {
  const button = main.querySelector("[data-select]"), section = button.closest("section");
  section.classList.toggle("selecting", on);
  button.querySelector("span").textContent = on ? "Cancel" : "Select";
  section.querySelector(".selected").hidden = !on;
  for (const li of squares()) on ? pick(li, false) : (li.classList.remove("picked"), li.querySelector("button")?.removeAttribute("aria-pressed"));
  for (const name of section.querySelectorAll(".season h3")) {
    if (!on) {
      name.replaceChildren(name.querySelector("span"));
      continue;
    }
    const label = document.createElement("label"), box = document.createElement("input");
    box.type = "checkbox";
    label.append(box, name.querySelector("span"));
    name.append(label);
  }
  if (on) tally();
}

// Before the episode's own dialog would open.
main.addEventListener("click", (event) => {
  if (event.target.closest("[data-select]")) return selecting(!main.querySelector(".selecting"));
  const li = event.target.closest(".selecting .season li");
  if (!li) return;
  event.stopImmediatePropagation();
  if (!li.dataset.id) return;
  const on = !li.classList.contains("picked");
  // A file goes as a whole.
  for (const one of squares()) if (one === li || li.dataset.file && one.dataset.file === li.dataset.file) pick(one, on);
  tally();
}, true);
main.addEventListener("change", (event) => {
  if (!event.target.matches(".season h3 input")) return;
  for (const li of event.target.closest(".season").querySelectorAll("li[data-id]")) pick(li, event.target.checked);
  tally();
});

// What Remove is about to delete.
function erases(form, ticked) {
  const all = form.querySelector("[name=all]"), seasons = [...form.querySelectorAll("[name=season]")], specials = Number(form.dataset.specials);
  if (ticked === all) for (const one of seasons) one.checked = all.checked;
  // Specials have no season, so only All files has those.
  else if (ticked) all.checked = specials === 0 && seasons.every((one) => one.checked);
  const says = form.querySelector(".tells"), gone = withFile(squares()).filter((li) => all.checked || seasons.some((one) => one.checked && one.value === li.dataset.season));
  const some = all.checked || gone.length > 0;
  form.querySelector(".btn-danger").disabled = !some;
  says.classList.toggle("sure", some);
  if (!some) return void (says.textContent = "Pick what to delete.");
  const film = form.dataset.film, isFilm = film !== undefined, more = all.checked && specials > 0;
  const much = main.querySelector(".selected[data-streams]") ? "" : film || size(bytesOf(gone) + (more ? Number(form.dataset.bytes) : 0));
  const what = isFilm ? "the file" : `${count(gone.length, "episode")}${more ? ` and ${count(specials, "special")}` : ""}`;
  const after = all.checked && form.dataset.leaves ? ` ${isFilm ? "The film" : "The show"} leaves ${form.dataset.leaves} too.` : "";
  says.textContent = `Deletes ${what}${much && `, ${much}${staysFor(gone)}`}.${after} This can't be undone.`;
}
main.addEventListener("change", (event) => {
  const form = event.target.closest("form.erase");
  if (form) erases(form, event.target);
});

// Asks before a button does something. The answer sends the form as if nothing had come in between.
const ask = document.getElementById("ask");
let sure;
document.addEventListener("submit", (event) => {
  const button = event.submitter;
  if (!button?.dataset.asks || button === sure) return;
  event.preventDefault();
  event.stopPropagation();
  ask.querySelector("h2").textContent = button.dataset.asks;
  ask.querySelector("p").textContent = button.dataset.tells;
  const yes = ask.querySelector(".end button");
  yes.textContent = button.dataset.yes || button.title || button.textContent.trim();
  yes.className = `btn ${"danger" in button.dataset ? "btn-danger" : "btn-primary"}`;
  yes.onclick = () => {
    ask.close();
    sure = button;
    button.form.requestSubmit(button);
    sure = undefined;
  };
  ask.showModal();
}, true);
ask.addEventListener("click", (event) => {
  if (event.target === ask || event.target.closest(".modal-close, .modal-close-too")) ask.close();
});

// Fills the swap dialog with other copies, asking again for as long as they're searched for. Only the last
// thing that was asked for counts.
let asked = 0, first;
async function offer(dialog, query) {
  const turn = ++asked, stale = () => turn !== asked || !dialog.isConnected;
  const part = (name) => dialog.querySelector(name);
  const say = (text) => { if (part("[role=status]").textContent !== text) part("[role=status]").textContent = text; };
  try {
    const res = await fetch(`${dialog.dataset.from}?${query}`);
    if (res.redirected) return location.reload(); // logged out
    const next = new DOMParser().parseFromString(await res.text(), "text/html").querySelector(".offer");
    if (stale()) return;
    if (!next) throw new Error(res.statusText);
    part(".offer").replaceWith(next);
    if (next.dataset.title) part("#swap-title").textContent = next.dataset.title;
    say(next.querySelector(".says")?.textContent ?? `${next.querySelectorAll("[name=choice]").length} copies found.`);
    const notice = next.querySelector("[data-paused]");
    if (notice) watch(dialog, notice, query, stale, say);
    if ("looking" in next.dataset) setTimeout(() => dialog.open && !stale() && offer(dialog, query), 2000);
  } catch {
    if (stale()) return;
    const text = document.createElement("p"), wait = document.createElement("div");
    text.textContent = "supervisarr didn't answer. Close this and try again in a moment.";
    wait.className = "wait";
    wait.append(text);
    part(".offer").replaceChildren(wait);
    say(text.textContent);
  }
}

// Asks each minute whether the indexers that a search went without are back, which searches nothing.
function watch(dialog, notice, query, stale, say) {
  const again = notice.querySelector("[data-again]");
  if (again) return again.addEventListener("click", () => offer(dialog, query));
  setTimeout(async () => {
    if (!dialog.open || stale() || !notice.isConnected) return;
    let next;
    try {
      const res = await fetch(notice.dataset.paused);
      if (res.redirected) return location.reload(); // logged out
      next = new DOMParser().parseFromString(await res.text(), "text/html").querySelector("[data-paused]");
    } catch {
      // supervisarr is restarting; the next try finds it.
    }
    if (stale() || !notice.isConnected) return;
    if (next) {
      notice.replaceWith(next);
      if (next.matches(".back")) say(next.querySelector("b").textContent);
    }
    watch(dialog, next ?? notice, query, stale, say);
  }, 60_000);
}

main.addEventListener("click", (event) => {
  const link = event.target.closest("#swap .link");
  if (!link || "again" in link.dataset) return;
  if (!("scopes" in link.dataset)) { // another copy for one part
    const pick = link.nextElementSibling;
    [link.hidden, pick.hidden] = [true, false];
    link.closest("li").querySelector("small").hidden = true; // the list says it
    return pick.focus();
  }
  const scopes = main.querySelector("#swap .scopes");
  main.querySelector("#swap .picks").hidden = true;
  scopes.hidden = false;
  document.getElementById("swap-title").textContent = scopes.dataset.title;
  scopes.querySelector(":checked").focus();
});

main.addEventListener("change", (event) => {
  const el = event.target;
  if (el.closest(".scope") && el.matches("select")) el.closest("li").querySelector("input").checked = true;
  if (el.matches("#swap [name=choice]")) {
    const does = main.querySelector("#swap .does");
    if (!does) return;
    does.querySelector("b").textContent = el.dataset.does;
    does.querySelector("small").textContent = el.dataset.says;
  }
  if (el.matches("#swap .parts select")) {
    const mine = el.closest("li").querySelector(".size"), parts = el.closest(".parts");
    mine.dataset.bytes = el.selectedOptions[0].dataset.bytes;
    mine.textContent = size(Number(mine.dataset.bytes));
    const total = [...parts.querySelectorAll(".size")].reduce((sum, one) => sum + Number(one.dataset.bytes), 0);
    parts.parentElement.querySelector("label .size").textContent = size(total);
  }
});

main.addEventListener("submit", (event) => {
  if (!event.target.matches("#swap .scopes")) return;
  event.preventDefault();
  offer(event.target.closest("dialog"), new URLSearchParams(new FormData(event.target)));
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

let seeing;
main.addEventListener("click", async (event) => {
  const eye = event.target.closest("[data-sees]");
  if (!eye || event.ctrlKey || event.metaKey || event.shiftKey) return;
  event.preventDefault();
  seeing = eye;
  const dialog = document.getElementById("watched"), part = () => dialog.querySelector(".sees");
  dialog.querySelector("h2").textContent = `${eye.dataset.word ?? "Watched"} ${eye.closest("li").querySelector(".poster-name").textContent}?`;
  part().textContent = "Loading…";
  dialog.showModal();
  const next = await fragment(eye.dataset.sees);
  if (seeing !== eye) return;
  if (next.matches(".sees")) part().replaceWith(next);
  else part().replaceChildren(next);
});
main.addEventListener("submit", async (event) => {
  const form = event.target, button = event.submitter;
  // How much of a show was watched is asked in a dialog, which is for the card that it was opened from.
  const asked = form.matches(".sees form") && seeing?.isConnected;
  if (!form.matches(".answers") && !asked) return;
  event.preventDefault();
  if (form.ariaBusy) return;
  form.ariaBusy = "true";
  const card = (asked ? seeing : form).closest("li"), shelf = card.parentElement;
  const heading = name(shelf), place = [...shelf.children].indexOf(card);
  try {
    const res = await fetch(button.getAttribute("formaction") ?? form.getAttribute("action"), { method: "POST", body: new URLSearchParams(new FormData(form, button)) });
    const text = await res.text();
    const page = new DOMParser().parseFromString(text, "text/html"), next = page.getElementById("main");
    if (!res.ok) return say([...page.querySelectorAll("#failed :is(h1, p)")].map((el) => el.textContent.replace(/\.?$/, ".")).join(" ") || text);
    if (!next) return location.reload(); // logged out
    if (asked) form.closest("dialog").close();
    const notice = next.querySelector(".alert-ok");
    say(notice.textContent);
    notice.remove();
    show(next);
    // The keyboard stays where it was, on the title that moved up.
    const same = [...main.querySelectorAll("section")].find((s) => s.querySelector("h2") && name(s) === heading);
    const cards = same?.querySelectorAll(":is(.shelf, .grid) > li") ?? [];
    const buttons = [...cards[Math.min(place, cards.length - 1)]?.querySelectorAll("button, a.mark") ?? []];
    (buttons.find((b) => b.value === button.value) ?? buttons[0])?.focus({ preventScroll: true }); // some can't be added
  } catch {
    say("supervisarr didn't answer. Try again in a moment.");
  } finally {
    form.ariaBusy = null;
  }
});

// Adding an indexer: the list, which is long, is read when it's first looked at, and then what is picked from it.
const adding = document.getElementById("add-indexer");
let blankPicking;
async function fragment(url, options) {
  try {
    const res = await fetch(url, options);
    if (!res.ok || res.redirected) throw 0;
    return new DOMParser().parseFromString(await res.text(), "text/html").body.firstElementChild;
  } catch {
    const p = document.createElement("p");
    p.className = "say bad";
    p.textContent = "supervisarr didn't answer. Try again in a moment.";
    return p;
  }
}
main.addEventListener("click", async (event) => {
  const title = adding?.querySelector("h2");
  if (event.target.closest('[data-opens="add-indexer"]')) {
    blankPicking ??= adding.querySelector(".picking").cloneNode(true);
    adding.querySelector(".picking").replaceWith(blankPicking.cloneNode(true));
    title.textContent = "Add an indexer";
    const at = adding.querySelector(".sites"), list = await fragment("/setup/indexers/sites");
    at.replaceWith(list);
    narrow();
  }
  const pick = event.target.closest("[data-site]");
  if (!pick) return;
  const at = adding.querySelector(".picking"), next = await fragment(`/setup/indexers/site?is=${encodeURIComponent(pick.dataset.site)}`);
  if (!at.isConnected) return;
  title.textContent = next.querySelector("h2")?.textContent ?? title.textContent;
  at.replaceWith(next);
  next.querySelector("select, button")?.focus();
});
function narrow() {
  const words = adding.querySelector(".find-box input").value.trim().toLowerCase(), rows = [...adding.querySelectorAll(".sites li")];
  for (const row of rows) row.hidden = !row.dataset.words.includes(words);
  const none = adding.querySelector(".sites p[hidden], .sites ul + p");
  if (none) [none.hidden, none.previousElementSibling.hidden] = [rows.some((row) => !row.hidden), !rows.some((row) => !row.hidden)];
}
adding?.addEventListener("input", (event) => event.target.matches(".find-box input") && narrow());

// Tries an indexer out, which can take a minute, and says how that went.
main.addEventListener("submit", async (event) => {
  const button = event.submitter;
  if (!button || !event.target.matches("form.indexer")) return;
  const form = event.target, says = (text) => {
    const p = document.createElement("p");
    [p.className, p.role, p.textContent] = ["say", "status", text];
    form.querySelector(".say").replaceWith(p);
  };
  if (button.value === "add") return says("Trying it out first. This can take a minute.");
  if (!("tries" in button.dataset)) return;
  event.preventDefault();
  button.disabled = true;
  says("Trying it. This can take a minute.");
  const body = new URLSearchParams(new FormData(form));
  body.set("do", "test");
  form.querySelector(".say").replaceWith(await fragment("/setup/indexers", { method: "POST", body }));
  button.disabled = false;
});
