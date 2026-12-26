// Shows what is logged as it happens, and searches as the reader types. Runs after refresh.js, for main.
{
  const find = document.getElementById("find"), pause = document.getElementById("pause"), fresh = main.querySelector(".fresh");
  const log = () => document.getElementById("log");
  let shown = log().innerHTML; // as it came, without what the reader opened since
  let waiting, paused = false, typing, asked = 0;

  // New entries go on top, so they wait for whoever has scrolled, opened or selected something.
  const reading = () => scrollY > 8 || log().contains(document.activeElement) || log().querySelector("details[open]") || !getSelection().isCollapsed;

  function draw(next) {
    shown = next.querySelector("#log").innerHTML;
    for (const part of [".chips", "#log", ".foot"]) {
      const now = main.querySelector(part), then = next.querySelector(part);
      if (now.outerHTML !== then.outerHTML) now.replaceWith(then);
    }
    waiting = undefined;
    fresh.replaceChildren();
  }

  // Returns the page as it is now, or nothing when it can't or something else was asked for meanwhile.
  async function load() {
    const turn = ++asked;
    try {
      const res = await fetch(location.href, { signal: AbortSignal.timeout(30_000) });
      if (res.redirected) return location.reload(); // logged out
      const next = new DOMParser().parseFromString(await res.text(), "text/html").getElementById("main");
      if (res.ok && turn === asked && next.querySelector("#log")) return next;
    } catch {
      // supervisarr is restarting; the next try finds it.
    }
  }

  async function follow() {
    if (!document.hidden && !paused && !typing) {
      const next = await load();
      if (next && !paused && !typing && next.querySelector("#log").innerHTML !== shown) {
        if (reading()) offer(next);
        else draw(next);
      }
    }
    setTimeout(follow, 5000);
  }
  setTimeout(follow, 5000);

  function offer(next) {
    waiting = next;
    if (fresh.firstChild) return; // it's announced once
    const button = document.createElement("button");
    button.type = "button";
    button.className = "btn btn-primary";
    button.textContent = "Show new entries";
    button.addEventListener("click", () => {
      draw(waiting);
      scrollTo(0, 0);
      main.querySelector("h1").focus({ preventScroll: true }); // the button is gone
    });
    fresh.append(button);
  }

  pause.hidden = false;
  pause.addEventListener("click", () => {
    paused = !paused;
    pause.textContent = paused ? "Resume updates" : "Pause updates";
  });

  find.addEventListener("input", () => {
    clearTimeout(typing);
    typing = setTimeout(async () => {
      const mine = typing, page = new URL(location.href), words = find.value.trim();
      if (words) page.searchParams.set("find", words);
      else page.searchParams.delete("find");
      history.replaceState(null, "", page);
      const next = await load();
      if (mine !== typing) return; // more was typed
      typing = undefined;
      if (!next) return;
      draw(next);
      document.getElementById("found").textContent = log().dataset.count;
    }, 300);
  });
}
