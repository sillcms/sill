// Which link of the body the writer looks at: the one under the mouse, or else
// the one that holds the caret or, in a body that is only read, the focus.

const LINK = '.body-editor .pt-editor a[href]';
// Added to the card, so moving the pointer onto it keeps it open.
export const CARD = 'ed-link-card';

const OPEN_AFTER = 500;
const CLOSE_AFTER = 200;

const linkAt = (node: Node | EventTarget | null | undefined): HTMLElement | null =>
  node instanceof Element ? node.closest<HTMLElement>(LINK) : node instanceof Node ? linkAt(node.parentElement) : null;

const onCard = (event: Event) => event.target instanceof Element && event.target.closest(`.${CARD}`) !== null;

function focusedLink(): HTMLElement | null {
  const active = document.activeElement;
  if (!active?.closest('.body-editor')) return null;
  if (active.matches(LINK)) return linkAt(active);
  const selection = document.getSelection();
  const link = linkAt(selection?.focusNode);
  // A selection that goes on past the link is not about the link.
  return link?.textContent.includes(selection?.toString() ?? '') ? link : null;
}

// Calls onLink with the link to show a card for, and with null to close it.
// Returns the function that stops watching.
export function watchLinks(onLink: (link: HTMLElement | null) => void): () => void {
  let hovered: HTMLElement | null = null;
  let focused: HTMLElement | null = null;
  // The address whose card typing or Escape closed. It stays closed until the
  // pointer and the caret have both left the link.
  let closed: string | null = null;
  let shown: HTMLElement | null = null;
  let next: HTMLElement | null = null;
  let touching = false;
  let timer = 0;

  function show(link: HTMLElement | null) {
    window.clearTimeout(timer);
    next = shown = link;
    onLink(link);
  }

  function update() {
    const wanted = [hovered, focused];
    if (!wanted.some((link) => link?.getAttribute('href') === closed)) closed = null;
    const link = wanted.find((one) => one && one.getAttribute('href') !== closed) ?? null;
    if (link === next) return;
    next = link;
    window.clearTimeout(timer);
    timer = window.setTimeout(show, link === null ? CLOSE_AFTER : shown ? 0 : OPEN_AFTER, link);
  }

  function close() {
    if (!next) return;
    closed = next.getAttribute('href');
    show(null);
  }

  const onPointer = (event: PointerEvent) => {
    touching = event.pointerType === 'touch';
    // A touch puts the caret in the link, or is a tap that onClick answers.
    hovered = touching ? null : onCard(event) ? shown : linkAt(event.target);
    update();
  };
  // The card lies over the text below the link. A press on it moves it away and
  // leaves the caret where it is.
  const onPress = (event: MouseEvent) => {
    if (!onCard(event)) return;
    event.preventDefault();
    close();
  };
  const onFocus = () => {
    focused = focusedLink();
    update();
  };
  // A link in a body that is only read opens on a tap. The first tap shows
  // where it leads instead.
  const onClick = (event: MouseEvent) => {
    const link = linkAt(event.target);
    if (!touching || !link || link === shown || link.closest('[contenteditable="true"]')) return;
    event.preventDefault();
    hovered = link;
    closed = null;
    show(link);
  };
  const onKey = (event: KeyboardEvent) => {
    if (event.key !== 'Escape' || event.isComposing || !shown) return;
    // So the same Escape does not also leave focus mode or close the section sheet.
    event.preventDefault();
    close();
  };
  const onInput = (event: Event) => {
    if (event.target instanceof Element && event.target.closest('.body-editor')) close();
  };

  const listeners = new AbortController();
  const { signal } = listeners;
  document.addEventListener('pointerover', onPointer, { signal });
  document.addEventListener('pointerdown', onPointer, { signal });
  document.addEventListener('mousedown', onPress, { signal });
  document.addEventListener('selectionchange', onFocus, { signal });
  document.addEventListener('focusin', onFocus, { signal });
  document.addEventListener('focusout', onFocus, { signal });
  document.addEventListener('beforeinput', onInput, { signal });
  document.addEventListener('click', onClick, { signal, capture: true });
  window.addEventListener('keydown', onKey, { signal, capture: true });
  return () => {
    listeners.abort();
    window.clearTimeout(timer);
  };
}
