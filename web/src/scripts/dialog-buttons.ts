// Browsers without invoker commands ignore a button's command and commandfor
// attributes, so this opens and closes the dialog those name.

export function supportsInvokers(buttonPrototype: object): boolean {
  return "commandForElement" in buttonPrototype;
}

/** Runs a button's command on its dialog; any other command does nothing. */
export function runDialogCommand(command: string | null, dialog: Pick<HTMLDialogElement, "open" | "showModal" | "close">) {
  if (command === "show-modal" && !dialog.open) dialog.showModal();
  else if (command === "close" && dialog.open) dialog.close();
}

/** Closes a dialog whose link goes to a fragment in the document already shown. */
export function closeForSamePageFragment(link: Pick<HTMLAnchorElement, "href"> | null, dialog: Pick<HTMLDialogElement, "open" | "close">, currentHref: string): boolean {
  if (!link || !dialog.open) return false;
  const target = new URL(link.href, currentHref);
  const current = new URL(currentHref);
  // hash is empty for a bare "#", which goes to the top of the page.
  if (!target.href.includes("#") || target.origin !== current.origin || target.pathname !== current.pathname || target.search !== current.search) return false;
  dialog.close();
  return true;
}

/** Moves an already open details fallback into its dialog replacement. */
export function moveOpenFallbackToDialog(
  fallback: Pick<HTMLDetailsElement, "open">,
  dialog: Pick<HTMLDialogElement, "open" | "showModal">,
  closeButton: { focus: () => void } | null,
): boolean {
  if (!fallback.open) return false;
  fallback.open = false;
  if (!dialog.open) dialog.showModal();
  closeButton?.focus();
  return true;
}

type ButtonState = Pick<HTMLButtonElement, "getAttribute" | "setAttribute">;

/** Keeps a show-modal button's expanded state with its dialog. */
export function syncDialogButtons(buttons: Iterable<ButtonState>, dialog: Pick<HTMLDialogElement, "id" | "open">) {
  for (const button of buttons) {
    if (button.getAttribute("commandfor") === dialog.id && button.getAttribute("command") === "show-modal") {
      button.setAttribute("aria-expanded", String(dialog.open));
    }
  }
}

type DialogForSync = Pick<HTMLDialogElement, "id" | "open"> & {
  addEventListener: (type: "close" | "toggle", listener: () => void) => void;
};

/** Syncs expanded state when a dialog opens or closes, however it was opened. */
export function installDialogStateSync(buttons: Iterable<ButtonState>, dialog: DialogForSync) {
  const sync = () => syncDialogButtons(buttons, dialog);
  dialog.addEventListener("close", sync);
  dialog.addEventListener("toggle", sync);
  sync();
  return sync;
}

export function initDialogButtons() {
  const dialogElement = typeof HTMLDialogElement === "undefined" ? null : HTMLDialogElement;
  if (!dialogElement) return;
  const buttons = document.querySelectorAll<HTMLButtonElement>("button[commandfor]");
  const fallbacks = new Map<string, HTMLElement>();
  for (const fallback of document.querySelectorAll<HTMLElement>("[data-dialog-fallback]")) {
    const id = fallback.getAttribute("data-dialog-fallback");
    if (id) fallbacks.set(id, fallback);
  }
  const invokers = supportsInvokers(HTMLButtonElement.prototype);
  const synced = new Set<HTMLDialogElement>();
  for (const button of buttons) {
    const dialog = document.getElementById(button.getAttribute("commandfor") ?? "");
    if (!(dialog instanceof dialogElement)) continue;
    const fallback = fallbacks.get(dialog.id);
    if (fallback && button.getAttribute("command") === "show-modal") {
      if (fallback instanceof HTMLDetailsElement) {
        moveOpenFallbackToDialog(fallback, dialog, dialog.querySelector<HTMLButtonElement>('button[command="close"]'));
      }
      fallback.hidden = true;
      button.hidden = false;
    }
    if (!synced.has(dialog)) {
      installDialogStateSync(buttons, dialog);
      dialog.addEventListener("click", (event) => {
        const link = event.target instanceof Element ? event.target.closest("a[href]") : null;
        if (link instanceof HTMLAnchorElement) closeForSamePageFragment(link, dialog, window.location.href);
      });
      synced.add(dialog);
    }
    if (invokers) continue;
    const sync = () => syncDialogButtons(buttons, dialog);
    button.addEventListener("click", () => {
      runDialogCommand(button.getAttribute("command"), dialog);
      sync();
    });
  }
}
