// The header menus work from CSS and <details> alone. This adds what those
// cannot do: Escape closes an open menu, and one that covers the page closes
// when focus or a press moves on.

const CLOSED = "data-submenu-closed";

/** Binds the submenus of every [data-submenus] element, which the theme's CSS opens on hover and focus. */
export function initSubmenus() {
  const items = [...document.querySelectorAll<HTMLElement>("[data-submenus] li")].filter((item) => item.querySelector(":scope > ul"));
  const isOpen = (item: HTMLElement) => (item.querySelector(":scope > ul")?.getClientRects().length ?? 0) > 0;
  const sync = () => {
    for (const item of items) item.querySelector(":scope > button")?.setAttribute("aria-expanded", String(isOpen(item)));
  };
  for (const item of items) {
    item.addEventListener("mouseenter", () => {
      item.removeAttribute(CLOSED);
      sync();
    });
    item.addEventListener("mouseleave", sync);
    item.addEventListener("focusin", (event) => {
      const from = event.relatedTarget;
      if (!(from instanceof Node && item.contains(from))) item.removeAttribute(CLOSED);
      setTimeout(sync);
    });
    // Later, because :focus-within may still have its old value during a focus event.
    item.addEventListener("focusout", () => setTimeout(sync));
    // Hover or focus has already opened the list for a pointer, so only a press
    // from the keyboard (detail 0) toggles it. A pointer's press only reopens.
    item.querySelector(":scope > button")?.addEventListener("click", (event) => {
      item.toggleAttribute(CLOSED, event instanceof MouseEvent && event.detail === 0 && isOpen(item));
      sync();
    });
  }
  document.addEventListener("keydown", (event) => {
    if (event.key !== "Escape") return;
    // The last open one is the innermost, so each press closes one level. The
    // one with focus goes before one that only the pointer holds open.
    const open = items.filter(isOpen);
    const item = open.filter((candidate) => candidate.contains(document.activeElement)).at(-1) ?? open.at(-1);
    if (!item) return;
    if (item.querySelector(":scope > ul")?.contains(document.activeElement)) {
      item.querySelector<HTMLElement>(":scope > a, :scope > button")?.focus();
    }
    item.setAttribute(CLOSED, "");
    sync();
  });
  sync();
}

/** Closes a <details data-menu-disclosure> on Escape and when focus or a press leaves it, since its open panel hides what is behind. */
export function initMenuDisclosures() {
  for (const details of document.querySelectorAll<HTMLDetailsElement>("details[data-menu-disclosure]")) {
    details.addEventListener("keydown", (event) => {
      if (event.key !== "Escape" || !details.open) return;
      details.open = false;
      details.querySelector("summary")?.focus();
    });
    // A press on something that takes no focus names no relatedTarget below.
    document.addEventListener("pointerdown", (event) => {
      if (event.target instanceof Node && !details.contains(event.target)) details.open = false;
    });
    details.addEventListener("focusout", (event) => {
      if (event.relatedTarget instanceof Node && !details.contains(event.relatedTarget)) details.open = false;
    });
  }
}
