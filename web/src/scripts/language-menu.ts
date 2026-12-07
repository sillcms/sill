// Binds every [data-language-menu] root: a [data-language-menu-trigger] button
// and a [data-language-menu-popover] holding a [focusgroup] list of items.

const GAP = 8;

// Index of the item to focus for a focusgroup movement key, or null for any other key.
export function focusIndex(key: string, current: number, length: number): number | null {
  if (key === "Home") return 0;
  if (key === "End") return length - 1;
  if (key === "ArrowDown") return (current + 1) % length;
  if (key === "ArrowUp") return (current - 1 + length) % length;
  return null;
}

interface Box {
  top: number;
  bottom: number;
  left: number;
}

// Places the menu below the trigger, or above when it only fits there, and
// keeps it inside the viewport horizontally.
export function fallbackPosition(
  trigger: Box,
  width: number,
  height: number,
  viewportWidth: number,
  viewportHeight: number,
): { top: number; left: number } {
  const flipUp = trigger.bottom + GAP + height > viewportHeight && trigger.top - height - GAP > 0;
  const top = flipUp ? trigger.top - height - GAP : trigger.bottom + GAP;
  const left = Math.min(Math.max(GAP, trigger.left), Math.max(GAP, viewportWidth - width - GAP));
  return { top, left };
}

// Without native popover there is no light dismiss, and a mouse open leaves
// focus outside the menu, so Escape has to be caught page-wide.
export function closeOnEscape(target: EventTarget, isOpen: () => boolean, close: () => void) {
  target.addEventListener("keydown", (event) => {
    if ((event as KeyboardEvent).key !== "Escape" || !isOpen()) return;
    event.preventDefault();
    close();
  });
}

const supportsPopover = () => Object.hasOwn(HTMLElement.prototype, "popover");
const supportsInvokers = () =>
  "commandForElement" in HTMLButtonElement.prototype || "command" in HTMLButtonElement.prototype;

function bindLanguageMenu(root: HTMLElement) {
  const trigger = root.querySelector("[data-language-menu-trigger]");
  const menu = root.querySelector("[data-language-menu-popover]");
  if (!(trigger instanceof HTMLButtonElement) || !(menu instanceof HTMLElement)) return;
  const group = menu.querySelector("[focusgroup]");
  if (!(group instanceof HTMLElement)) return;

  let enterOnOpen = false;
  const popover = supportsPopover();
  const anchorPositioning = CSS.supports("position-area: block-end");
  const items = () =>
    [...group.querySelectorAll<HTMLElement>("a, button")].filter(
      (item) => !item.hidden && item.getAttribute("aria-disabled") !== "true",
    );
  const isOpen = () => menu.classList.contains("manual-open") || menu.matches(":popover-open");
  const focusFirst = () => items()[0]?.focus({ preventScroll: true });

  if (!supportsInvokers() && popover) trigger.setAttribute("popovertarget", menu.id);
  if (!popover) menu.classList.add("manual-popover");

  const positionMenuFallback = () => {
    if (!popover || anchorPositioning || !isOpen()) return;
    menu.style.position = "fixed";
    menu.style.inset = "auto";
    menu.style.margin = "0";
    menu.style.maxInlineSize = "calc(100vw - 1rem)";
    menu.style.top = "0px";
    menu.style.left = "0px";
    const { top, left } = fallbackPosition(
      trigger.getBoundingClientRect(),
      menu.offsetWidth,
      menu.offsetHeight,
      innerWidth,
      innerHeight,
    );
    menu.style.top = `${top}px`;
    menu.style.left = `${left}px`;
  };

  const openMenu = (enter: boolean) => {
    if (enter) enterOnOpen = true;
    if (popover) {
      if (!isOpen()) trigger.click();
      else if (enter) focusFirst();
      return;
    }
    menu.classList.add("manual-open");
    trigger.setAttribute("aria-expanded", "true");
    if (enter) focusFirst();
    enterOnOpen = false;
  };

  const closeMenu = () => {
    if (!isOpen()) return;
    if (popover) {
      menu.hidePopover();
    } else {
      menu.classList.remove("manual-open");
      trigger.setAttribute("aria-expanded", "false");
    }
  };

  trigger.addEventListener("keydown", (event) => {
    if (event.key === "ArrowDown") {
      event.preventDefault();
      openMenu(true);
    } else if ((event.key === "Enter" || event.key === " ") && !isOpen()) {
      enterOnOpen = true;
    }
  });

  if (!popover) {
    trigger.addEventListener("click", () => (isOpen() ? closeMenu() : openMenu(enterOnOpen)));
    closeOnEscape(document, isOpen, () => {
      trigger.focus({ preventScroll: true });
      closeMenu();
    });
  }

  menu.addEventListener("toggle", (event) => {
    const open = "newState" in event ? (event as ToggleEvent).newState === "open" : isOpen();
    trigger.setAttribute("aria-expanded", String(open));
    if (open) {
      positionMenuFallback();
      if (enterOnOpen) focusFirst();
    } else if (menu.contains(document.activeElement)) {
      trigger.focus({ preventScroll: true });
    }
    enterOnOpen = false;
  });

  // focusgroup is new. Until it is native, provide the menu roles and the
  // arrow/Home/End movement it specifies. Never install both implementations.
  if (!("focusGroup" in HTMLElement.prototype)) {
    group.setAttribute("role", "menu");
    for (const item of items()) if (!item.hasAttribute("role")) item.setAttribute("role", "menuitem");
    group.addEventListener(
      "keydown",
      (event) => {
        const list = items();
        const current = document.activeElement instanceof HTMLElement ? list.indexOf(document.activeElement) : -1;
        if (current < 0) return;
        const next = focusIndex(event.key, current, list.length);
        if (next === null) return;
        event.preventDefault();
        event.stopImmediatePropagation();
        list[next]?.focus({ preventScroll: true });
      },
      true,
    );
  }

  const focusAfterMenu = (reverse: boolean) => {
    const focusables = [
      ...document.querySelectorAll<HTMLElement>(
        'a[href], button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])',
      ),
    ].filter((element) => !menu.contains(element) && element.getClientRects().length > 0);
    const index = focusables.indexOf(trigger);
    focusables[index + (reverse ? -1 : 1)]?.focus({ preventScroll: true });
  };

  group.addEventListener("keydown", (event) => {
    if (event.key === "Escape") {
      event.preventDefault();
      event.stopPropagation();
      trigger.focus({ preventScroll: true });
      closeMenu();
    } else if (event.key === "Tab") {
      event.preventDefault();
      closeMenu();
      focusAfterMenu(event.shiftKey);
    }
  });

  group.addEventListener("pointermove", (event) => {
    const item = event.target instanceof Element ? event.target.closest("a, button") : null;
    if (!(item instanceof HTMLElement) || !group.contains(item)) return;
    const underPointer = document.elementFromPoint(event.clientX, event.clientY);
    if (underPointer && item.contains(underPointer)) item.focus({ preventScroll: true });
  });

  const closeIfOutside = (event: Event) => {
    if (!(event.target instanceof Node)) return;
    if (!trigger.contains(event.target) && !menu.contains(event.target)) closeMenu();
  };
  document.addEventListener("focusin", closeIfOutside);
  document.addEventListener("pointerdown", closeIfOutside);
  window.addEventListener("resize", positionMenuFallback, { passive: true });
}

export function initLanguageMenus() {
  for (const root of document.querySelectorAll<HTMLElement>("[data-language-menu]")) bindLanguageMenu(root);
}
