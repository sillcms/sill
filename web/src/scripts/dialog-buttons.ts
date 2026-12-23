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

type ButtonState = Pick<HTMLButtonElement, "getAttribute" | "setAttribute">;

/** Keeps a show-modal button's expanded state with its dialog in the fallback. */
export function syncDialogButtons(buttons: Iterable<ButtonState>, dialog: Pick<HTMLDialogElement, "id" | "open">) {
  for (const button of buttons) {
    if (button.getAttribute("commandfor") === dialog.id && button.getAttribute("command") === "show-modal") {
      button.setAttribute("aria-expanded", String(dialog.open));
    }
  }
}

export function initDialogButtons() {
  if (supportsInvokers(HTMLButtonElement.prototype)) return;
  const buttons = document.querySelectorAll("button[commandfor]");
  for (const button of buttons) {
    const dialog = document.getElementById(button.getAttribute("commandfor") ?? "");
    if (!(dialog instanceof HTMLDialogElement)) continue;
    const sync = () => syncDialogButtons(buttons, dialog);
    button.addEventListener("click", () => {
      runDialogCommand(button.getAttribute("command"), dialog);
      sync();
    });
    dialog.addEventListener("close", sync);
    sync();
  }
}
