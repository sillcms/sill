// The edit layer of the editor's live preview (#783): hover outlines, the
// selected section's ring, name, status line and menu, and the add-section
// lines. It is drawn in one custom element with a shadow root, so the theme's
// CSS and this layer cannot change each other, and it stays passive until the
// admin turns editing on.
import { editText, readText, textHolder, type TextEditor, TYPING_CSS, writeText } from "./live-edit-text";
import { adminOriginFrom, type Answers, type Count, frameMessage, historyStep, newSession, parseAdminMessage, tokenFrom, type Action, type FrameMessage } from "./live-edit-protocol";

const SECTION = "[data-sill-section]";
const FIELD = "[data-sill-field]";

const NAMES: Record<string, string> = {
  sectionHero: "Hero",
  sectionColumns: "Columns",
  sectionCards: "Cards",
  sectionCta: "Call to action",
  sectionFaq: "FAQ",
  sectionQuote: "Quote",
  sectionLogos: "Logos",
  sectionInstall: "Install command",
  sectionComparison: "Comparison",
};

/** A section's name for its outline, from its data-sill-type. */
export function sectionName(type: string | null): string {
  return (type && NAMES[type]) ?? "Section";
}

/** A field path as words for the status line: "cards.1.title" reads "Card 2 title". */
export function fieldName(path: string): string {
  const parts = path.split(".");
  const words = parts.map((part, i) => {
    if (/^\d+$/.test(part)) return String(Number(part) + 1);
    return /^\d+$/.test(parts[i + 1] ?? "") ? part.replace(/s$/, "") : part;
  });
  const text = words.join(" ").replace(/([a-z])([A-Z])/g, "$1 $2").toLowerCase();
  return text.charAt(0).toUpperCase() + text.slice(1);
}

const CSS = `
:host { all: initial; position: fixed; inset: 0; pointer-events: none; z-index: 2147483647; font: 500 12px/1.3 system-ui, sans-serif; }
[hidden] { display: none !important; }
.box { position: absolute; top: 0; left: 0; box-sizing: border-box; border-radius: 2px; }.hover { outline: 1px dashed #2563eb; outline-offset: -1px; }
.selected { outline: 2px solid #2563eb; outline-offset: -2px; }
.tag, .bar { position: absolute; left: 0; bottom: 100%; display: flex; align-items: center; gap: 8px; padding: 4px 8px; color: #fff; background: #2563eb; border-radius: 4px 4px 0 0; white-space: nowrap; }
.box[data-inside] .tag, .box[data-inside] .bar { bottom: auto; top: 0; border-radius: 0 0 4px 0; }
.bar { pointer-events: auto; }
.status { font-weight: 400; opacity: 0.9; }
[role="toolbar"] { display: flex; gap: 2px; margin-inline-start: 4px; }
button { all: unset; box-sizing: border-box; display: inline-grid; place-items: center; min-width: 24px; height: 24px; padding: 0 6px; border-radius: 4px; color: inherit; cursor: pointer; font: inherit; }
button:hover { background: rgb(255 255 255 / 0.18); }
button:focus-visible { outline: 2px solid #fff; outline-offset: -2px; }
button:disabled { opacity: 0.45; cursor: default; }
svg { width: 16px; height: 16px; fill: none; stroke: currentColor; stroke-width: 2; stroke-linecap: round; stroke-linejoin: round; }
.add { position: absolute; top: 0; left: 0; height: 24px; display: grid; place-items: center end; padding-inline-end: 8px; box-sizing: border-box; pointer-events: auto; opacity: 0; transition: opacity 0.12s; }
.add::before { content: ""; position: absolute; inset: 11px 0 auto; height: 2px; background: #2563eb; }
.add:hover, .add:focus-within { opacity: 1; }
.add button { position: relative; color: #fff; background: #2563eb; border-radius: 12px; padding: 0 10px; }
@media (width < 600px) { .status { display: none; } }
@media (prefers-reduced-motion: reduce) { .add { transition: none; } }
`;

const icon = (d: string) => `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="${d}"/></svg>`;
const MENU: { action: Action; label: string; d: string }[] = [
  { action: "up", label: "Move up", d: "M12 19V5M5 12l7-7 7 7" },
  { action: "down", label: "Move down", d: "M12 5v14M19 12l-7 7-7-7" },
  { action: "duplicate", label: "Duplicate", d: "M8 8h12v12H8zM16 8V4H4v12h4" },
  { action: "hide", label: "Hide on site", d: "M3 3l18 18M10.6 5.1A10 10 0 0 1 22 12a17 17 0 0 1-3 3.6M6.6 6.6A17 17 0 0 0 2 12s3.6 7 10 7a9.7 9.7 0 0 0 5.4-1.6" },
  { action: "delete", label: "Delete", d: "M3 6h18M8 6V4h8v2M6 6l1 14h10l1-14" },
];

/** The drawing of one section, under a preview address whose own path may or may not end in a slash. */
export function sectionURL(href: string, key: string): URL {
  const base = new URL(href);
  if (!base.pathname.endsWith("/")) base.pathname += "/";
  return new URL(`section/${encodeURIComponent(key)}/`, base);
}

export function startLiveEdit(): () => void {
  const admin = adminOriginFrom(location.hash);
  const token = tokenFrom(location.hash);
  if (!admin || !token || window.parent === window) return () => {};
  const parent = window.parent;
  const post = (message: FrameMessage) => parent.postMessage(frameMessage(message, token), admin);
  const listeners = new AbortController();
  const { signal } = listeners;
  let disposed = false;

  const host = document.createElement("sill-live-edit");
  const root = host.attachShadow({ mode: "open" });
  const sheet = new CSSStyleSheet();
  sheet.replaceSync(CSS);
  // Where the boxes and lines sit changes with every scroll, so it goes in a
  // second sheet that draw() rewrites: the page never gets a style attribute.
  const geometry = new CSSStyleSheet();
  root.adoptedStyleSheets = [sheet, geometry];
  const typingSheet = new CSSStyleSheet();
  typingSheet.replaceSync(TYPING_CSS);
  document.adoptedStyleSheets = [...document.adoptedStyleSheets, typingSheet];
  root.innerHTML = `
    <div class="box hover" hidden><span class="tag"></span></div>
    <div class="box selected" hidden>
      <div class="bar">
        <span class="name"></span><span class="status" role="status"></span>
        <div role="toolbar" aria-label="Section actions" focusgroup="toolbar">
          ${MENU.map((m) => `<button type="button" data-action="${m.action}" aria-label="${m.label}" title="${m.label}">${icon(m.d)}</button>`).join("")}
        </div>
      </div>
    </div>
    <div class="adds"></div>`;
  const q = <T extends Element>(selector: string) => {
    const el = root.querySelector<T>(selector);
    if (!el) throw new Error(selector);
    return el;
  };
  const hoverBox = q<HTMLElement>(".hover");
  const hoverTag = q<HTMLElement>(".tag");
  const selectedBox = q<HTMLElement>(".selected");
  const nameEl = q<HTMLElement>(".name");
  const statusEl = q<HTMLElement>(".status");
  const toolbar = q<HTMLElement>("[role=toolbar]");
  const adds = q<HTMLElement>(".adds");
  const buttons = [...toolbar.querySelectorAll<HTMLButtonElement>("button")];

  let edit = false;
  let selected: string | null = null;
  let hovered: Element | null = null;
  // The field last clicked, named in the status line while its section stays selected.
  // session names the click until its answer starts the typing.
  let clicked: { key: string; field: string; marked: HTMLElement; x: number; y: number; session: string | null } | null = null;
  // The field being typed in on the page.
  let typing: { key: string; field: string; editor: TextEditor; count: Count } | null = null;
  // The newest typing and its last message to the admin, kept after the
  // typing ends: a text answering anything older would put back what was typed over.
  let newest: Answers | null = null;
  // The sections this layer made focusable, so turning editing off undoes only that.
  const focusable = new Set<Element>();

  const sections = () => [...document.querySelectorAll<HTMLElement>(SECTION)];
  const keyOf = (el: Element) => el.getAttribute("data-sill-section") ?? "";
  const find = (key: string | null) => (key === null ? undefined : sections().find((s) => keyOf(s) === key));

  function makeFocusable(section: Element) {
    for (const el of [section, ...section.querySelectorAll(FIELD)]) {
      if (!(el instanceof HTMLElement) || el.hasAttribute("tabindex") || el.tabIndex >= 0) continue;
      el.tabIndex = 0;
      focusable.add(el);
    }
  }

  // The rule that puts a box over a rect; a section at the top of the view keeps its label inside the ring.
  function place(box: HTMLElement, selector: string, rect: DOMRect, rules: string[]) {
    rules.push(`${selector} { translate: ${rect.left}px ${rect.top}px; width: ${rect.width}px; height: ${rect.height}px; }`);
    box.toggleAttribute("data-inside", rect.top < 32);
  }

  // Keeps one enabled button in the tab order, where the browser has no focusgroup.
  const roving = !("focusGroup" in HTMLElement.prototype);
  function syncTabStop() {
    if (!roving) return;
    const enabled = buttons.filter((b) => !b.disabled);
    const keep = enabled.find((b) => b.tabIndex === 0) ?? enabled[0];
    for (const b of buttons) b.tabIndex = b === keep ? 0 : -1;
  }

  function addLine(key: string, where: "add-before" | "add-after") {
    const line = document.createElement("div");
    line.className = "add";
    line.dataset.key = key;
    line.dataset.where = where;
    const button = document.createElement("button");
    button.type = "button";
    button.textContent = "Add section";
    button.addEventListener("click", () => post({ type: "action", action: where, key }));
    line.append(button);
    return line;
  }

  function buildAdds() {
    const list = edit ? sections() : [];
    const lines = list.map((s) => addLine(keyOf(s), "add-after"));
    const first = list[0];
    if (first) lines.unshift(addLine(keyOf(first), "add-before"));
    adds.replaceChildren(...lines);
  }

  function draw() {
    const rules: string[] = [];
    const hover = edit && hovered && keyOf(hovered) !== selected ? hovered : null;
    hoverBox.hidden = !hover;
    if (hover) {
      place(hoverBox, ".hover", hover.getBoundingClientRect(), rules);
      hoverTag.textContent = sectionName(hover.getAttribute("data-sill-type"));
    }
    const list = sections();
    const current = edit ? find(selected) : undefined;
    selectedBox.hidden = !current;
    if (current) {
      place(selectedBox, ".selected", current.getBoundingClientRect(), rules);
      nameEl.textContent = sectionName(current.getAttribute("data-sill-type"));
      statusEl.textContent = clicked && clicked.key === selected ? `Editing ${fieldName(clicked.field).toLowerCase()}` : "Editing in the side panel";
      const at = list.indexOf(current);
      for (const b of buttons) {
        if (b.dataset.action === "up") b.disabled = at === 0;
        if (b.dataset.action === "down") b.disabled = at === list.length - 1;
      }
      syncTabStop();
    }
    adds.querySelectorAll<HTMLElement>(".add").forEach((line, i) => {
      const section = find(line.dataset.key ?? null);
      if (!section) return;
      line.dataset.i = String(i);
      const rect = section.getBoundingClientRect();
      const y = line.dataset.where === "add-before" ? rect.top : rect.bottom;
      rules.push(`.add[data-i="${i}"] { translate: ${rect.left}px ${y - 12}px; width: ${rect.width}px; }`);
    });
    geometry.replaceSync(rules.join("\n"));
  }

  let frame = 0;
  const redraw = () => {
    if (disposed || frame) return;
    frame = requestAnimationFrame(() => {
      frame = 0;
      draw();
    });
  };

  const fieldsIn = (section: Element | undefined, field: string) =>
    [...(section?.querySelectorAll<HTMLElement>(FIELD) ?? [])].filter((el) => el.getAttribute("data-sill-field") === field);

  // The newest text of each field typed here or in the form, by section. A
  // section drawn from a draft sent earlier gets these again.
  const texts = new Map<string, Map<string, string>>();
  function remember(key: string, field: string, text: string) {
    const known = texts.get(key) ?? new Map<string, string>();
    texts.set(key, known.set(field, text));
  }

  function showText(key: string, field: string, text: string, answers?: Answers) {
    if (answers && (answers.session !== newest?.session || answers.n !== newest.n)) return;
    // The admin ended this typing itself, with an undo pressed outside the page.
    if (!answers && typing?.key === key && typing.field === field) typing.editor.stop();
    const here = typing?.key === key && typing.field === field ? typing : null;
    remember(key, field, text);
    for (const marked of fieldsIn(find(key), field)) {
      if (here && marked.contains(here.editor.el)) {
        if (here.editor.set(text) && answers) here.count.seen = answers.n;
        continue;
      }
      const el = textHolder(marked);
      if (readText(el) !== text) writeText(el, text);
    }
    redraw();
  }

  // Sections whose redraw waits until typing in them ends.
  const held = new Set<string>();
  // The wait lets a press that ended the typing finish as a click on the
  // element it began on, which the redraw replaces.
  const SWAP_AFTER_TYPING_MS = 500;

  function sendInput(key: string, field: string, text: string, count: Count) {
    count.n++;
    remember(key, field, text);
    post({ type: "input", key, field, text, ...count });
  }

  function startTyping(key: string, field: string, text: string, session: string) {
    const section = find(key);
    // An answer to any click but the last one starts nothing: the admin has
    // moved on to the later click, or is about to.
    const marked = edit && section && clicked?.session === session ? (section.contains(clicked.marked) ? clicked.marked : fieldsIn(section, field)[0]) : undefined;
    if (!section || !clicked || !marked) {
      post({ type: "edit-end", key, field, session });
      return;
    }
    clicked.session = null;
    const count: Count = { session, n: 0, seen: 0 };
    newest = count;
    remember(key, field, text);
    const editor = editText(textHolder(marked), {
      text,
      name: fieldName(field),
      multiline: marked.hasAttribute("data-sill-multiline"),
      point: clicked,
      onInput(next) {
        sendInput(key, field, next, count);
        redraw();
      },
      // A step counts as a message of the typing, so an answer to anything
      // before it is dropped, and the admin can tell what was typed on the text from before it.
      onHistory(step) {
        count.n++;
        post({ type: "history", step, from: { ...count, text: readText(editor.el) } });
      },
      onEnd(byKey) {
        typing = null;
        post({ type: "edit-end", key, field, session });
        if (byKey) marked.focus({ preventScroll: true });
        setTimeout(() => {
          if (held.delete(key)) void swap(key);
        }, SWAP_AFTER_TYPING_MS);
        redraw();
      },
    });
    typing = { key, field, editor, count };
    redraw();
  }

  function setEdit(on: boolean) {
    if (on === edit) return;
    edit = on;
    if (on) {
      for (const s of sections()) makeFocusable(s);
    } else {
      for (const s of focusable) s.removeAttribute("tabindex");
      focusable.clear();
      hovered = null;
    }
    buildAdds();
    redraw();
  }

  // marked is the clicked field's element; the admin opens its popover beside it.
  function select(section: Element, marked: HTMLElement | null, at = { x: 0, y: 0 }) {
    // The typing before ends first, so the admin has all of it before the click.
    typing?.editor.stop();
    const key = keyOf(section);
    const field = marked?.getAttribute("data-sill-field");
    // Quick clicks on one field are one click, so the first answer starts the
    // typing and nothing typed waits for the second.
    const session = (clicked?.key === key && clicked.field === field && clicked.session) || newSession();
    clicked = marked && field ? { key, field, marked, ...at, session } : null;
    if (!marked || !field) {
      post({ type: "select", key });
      return;
    }
    const { x, y, width, height } = marked.getBoundingClientRect();
    post({ type: "select", key, field, rect: { x, y, width, height }, session });
  }

  // A roving tab stop for the menu where the browser has no focusgroup.
  if (roving) {
    syncTabStop();
    toolbar.addEventListener("keydown", (e) => {
      const step = e.key === "ArrowRight" ? 1 : e.key === "ArrowLeft" ? -1 : 0;
      if (!step) return;
      const enabled = buttons.filter((b) => !b.disabled);
      const active = root.activeElement;
      const at = enabled.findIndex((b) => b === active);
      const next = enabled[(at + step + enabled.length) % enabled.length];
      if (!next) return;
      e.preventDefault();
      for (const b of buttons) b.tabIndex = b === next ? 0 : -1;
      next.focus();
    }, { signal });
  }
  toolbar.addEventListener("click", (e) => {
    const button = e.target instanceof Element ? e.target.closest("button") : null;
    const action = MENU.find((m) => m.action === button?.dataset.action)?.action;
    if (action && selected !== null) post({ type: "action", action, key: selected });
  }, { signal });

  // Capture runs before the theme's own handlers, so a click on a link inside a
  // section selects it instead of leaving the page. Alt (Option) or Edit off
  // lets the click through.
  document.addEventListener(
    "click",
    (e) => {
      if (!edit || !(e.target instanceof Element)) return;
      if (e.altKey) {
        // Browsers download a link on Alt (Option) click, so the layer follows it.
        const link = e.target.closest("a[href]");
        if (link instanceof HTMLAnchorElement) {
          e.preventDefault();
          location.assign(link.href);
        }
        return;
      }
      const section = e.target.closest(SECTION);
      if (!section) return;
      e.preventDefault();
      e.stopPropagation();
      // A click in the text being typed only moves its caret.
      if (typing?.editor.el.contains(e.target)) return;
      const field = e.target.closest<HTMLElement>(FIELD);
      select(section, field && section.contains(field) ? field : null, { x: e.clientX, y: e.clientY });
    },
    { capture: true, signal },
  );
  document.addEventListener("keydown", (e) => {
    if (!edit) return;
    const target = e.target instanceof Element ? e.target : null;
    const step = historyStep(e);
    if (step) {
      // A field of the page itself keeps its own undo.
      if (e.defaultPrevented || target?.closest("input, textarea, [contenteditable]")) return;
      e.preventDefault();
      post({ type: "history", step });
      return;
    }
    if (e.key === "Enter" && target?.matches(SECTION)) {
      e.preventDefault();
      select(target, null);
    } else if (e.key === "Enter" && target instanceof HTMLElement && target.matches(FIELD)) {
      const section = target.closest(SECTION);
      if (!section) return;
      e.preventDefault();
      const rect = target.getBoundingClientRect();
      select(section, target, { x: rect.left + rect.width / 2, y: rect.top + rect.height / 2 });
    } else if (e.key === "Escape" && selected !== null) {
      selected = null;
      clicked = null;
      post({ type: "select", key: null });
      redraw();
    }
  }, { signal });
  const hoverOn = (e: Event) => {
    if (e instanceof MouseEvent && e.altKey) hovered = null;
    else hovered = e.target instanceof Element ? e.target.closest(SECTION) : null;
    redraw();
  };
  document.addEventListener("pointerover", hoverOn, { signal });
  document.addEventListener("focusin", hoverOn, { signal });
  document.documentElement.addEventListener("pointerleave", () => {
    hovered = null;
    redraw();
  }, { signal });
  // Focus the admin gives back when its popover closes lands on the document,
  // not on what was clicked; put it on that field, or on its section when the
  // field takes no focus, so Tab goes on from there.
  addEventListener("focus", () => {
    if (!edit || !clicked || document.activeElement !== document.body) return;
    const { key, field } = clicked;
    const section = find(key);
    fieldsIn(section, field)[0]?.focus({ preventScroll: true });
    if (document.activeElement === document.body) section?.focus({ preventScroll: true });
  }, { signal });
  addEventListener("scroll", redraw, { passive: true, signal });
  addEventListener("resize", redraw, { signal });
  const sizeObserver = new ResizeObserver(redraw);
  sizeObserver.observe(document.body);

  // The newest swap asked for per section; an older answer that arrives late is dropped.
  const swaps = new Map<string, number>();
  let swapCount = 0;
  // Swapping in place keeps the page's scroll position and every other node.
  async function swap(key: string) {
    if (disposed) return;
    if (typing?.key === key) {
      held.add(key);
      return;
    }
    const ticket = ++swapCount;
    swaps.set(key, ticket);
    let next: Element | undefined;
    try {
      const response = await fetch(sectionURL(location.href, key), { cache: "no-store", credentials: "omit" });
      if (response.ok) {
        const parsed = document.createElement("template");
        parsed.innerHTML = await response.text();
        next = [...parsed.content.querySelectorAll(SECTION)].find((s) => keyOf(s) === key);
      }
    } catch {
      next = undefined;
    }
    if (disposed || swaps.get(key) !== ticket) return;
    swaps.delete(key);
    // Typing began while the section was on its way.
    if (typing?.key === key) {
      held.add(key);
      return;
    }
    const old = find(key);
    if (!old || !(next instanceof HTMLElement)) {
      post({ type: "swap-failed", key });
      return;
    }
    for (const el of [...focusable]) if (el === old || old.contains(el)) focusable.delete(el);
    if (edit) makeFocusable(next);
    if (hovered === old) hovered = next;
    // Compared without spacing, which the page trims, so a theme's own markup inside an unchanged text stays.
    const flat = (text: string) => text.replace(/\s+/g, " ").trim();
    for (const [field, text] of texts.get(key) ?? []) {
      for (const marked of fieldsIn(next, field)) {
        const el = textHolder(marked);
        if (flat(readText(el)) !== flat(text)) writeText(el, text);
      }
    }
    // Focus on the old section, or on something inside it, would be dropped by
    // the swap; move it to the same field where there is one. Focus elsewhere
    // (the admin's form is in the parent window) is left alone.
    const active = document.activeElement;
    const focused = active instanceof HTMLElement ? active.closest(FIELD) : null;
    const focusedPath = focused && old.contains(focused) ? focused.getAttribute("data-sill-field") : null;
    const hadFocus = old.contains(active);
    old.replaceWith(next);
    if (hadFocus) {
      const field = focusedPath ? fieldsIn(next, focusedPath)[0] : undefined;
      field?.focus({ preventScroll: true });
      if (document.activeElement !== field) {
        if (next.tabIndex < 0) next.tabIndex = -1;
        next.focus({ preventScroll: true });
      }
    }
    redraw();
  }

  addEventListener("message", (event) => {
    const message = parseAdminMessage(event, { origin: admin, source: parent });
    if (!message) return;
    if (message.type === "reload") {
      post({ type: "reload-ack" });
      location.reload();
      return;
    }
    if (message.type === "swap") {
      void swap(message.key);
      return;
    }
    if (message.type === "set-text") {
      showText(message.key, message.field, message.text, message.answers);
      return;
    }
    if (message.type === "edit-text") {
      startTyping(message.key, message.field, message.text, message.session);
      return;
    }
    if (typing && (!message.edit || message.key !== typing.key)) typing.editor.stop();
    selected = message.key;
    if (selected === null) clicked = null;
    setEdit(message.edit);
    redraw();
  }, { signal });

  addEventListener("pagehide", () => post({ type: "leaving" }), { signal });
  document.body.append(host);
  post({ type: "ready" });

  return () => {
    if (disposed) return;
    disposed = true;
    listeners.abort();
    typing?.editor.stop();
    sizeObserver.disconnect();
    if (frame) cancelAnimationFrame(frame);
    for (const el of focusable) el.removeAttribute("tabindex");
    focusable.clear();
    document.adoptedStyleSheets = document.adoptedStyleSheets.filter((sheet) => sheet !== typingSheet);
    host.remove();
  };
}
