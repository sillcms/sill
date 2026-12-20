// Adds a Copy button to each install command box (#752). The button exists
// only when this script runs, so without JavaScript the command stays plain,
// selectable text.

const RESET_MS = 3000;

/** The text a Copy button writes: the command without line breaks at either end. */
export function commandText(raw: string): string {
  return raw.replace(/^[\r\n]+|[\r\n]+$/g, "");
}

let lastMessage = "";

// VoiceOver skips a message equal to the last one from the same region, so a
// repeat gets a no-break space, which is not read aloud.
export function announcement(message: string, last: string): string {
  return message === last ? `${message}\u00A0` : message;
}

function addButton(box: HTMLElement) {
  const code = box.querySelector("code");
  if (!code || box.querySelector("button")) return;
  const button = document.createElement("button");
  button.type = "button";
  button.className = "cms-copy-button";
  button.textContent = "Copy";
  const labelId = box.dataset.labelId;
  if (labelId) button.setAttribute("aria-describedby", labelId);
  const status = document.createElement("span");
  status.className = "cms-copy-status";
  status.setAttribute("role", "status");
  box.append(button, status);

  let timer: ReturnType<typeof setTimeout> | undefined;
  const report = (message: string) => {
    clearTimeout(timer);
    button.textContent = message;
    const spoken = announcement(message, lastMessage);
    lastMessage = spoken;
    status.textContent = spoken;
    timer = setTimeout(() => {
      button.textContent = "Copy";
      status.textContent = "";
    }, RESET_MS);
  };
  // Enter and Space activate a native button with a click, so one listener
  // serves mouse and keyboard, and focus stays on the button.
  button.addEventListener("click", async () => {
    try {
      await navigator.clipboard.writeText(commandText(code.textContent ?? ""));
      report("Copied");
    } catch {
      report("Copy failed");
    }
  });
}

export function initCopyButtons() {
  for (const box of document.querySelectorAll<HTMLElement>("[data-copy-command]")) addButton(box);
}
