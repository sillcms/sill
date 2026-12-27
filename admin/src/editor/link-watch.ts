// Which link of the body the writer looks at: the one under the mouse, or else
// the one that holds the caret or, in a body that is only read, the focus.

const LINK = '.body-editor .pt-editor a[href]';
// Added to the card, so moving the pointer onto it keeps it open.
export const CARD = 'ed-link-card';

const OPEN_AFTER = 500;
const CLOSE_AFTER = 200;

const linkAt = (node: Node | EventTarget | null | undefined): HTMLElement | null =>
  node instanceof Element ? node.closest<HTMLElement>(LINK) : node instanceof Node ? linkAt(node.parentElement) : null;

const address = (link: HTMLElement | null) => link?.getAttribute('href');

const onCard = (event: Event) => event.target instanceof Element && event.target.closest(`.${CARD}`) !== null;

function focusedLink(): HTMLElement | null {
  const active = document.activeElement;
  if (!active?.closest('.body-editor')) return null;
  if (active.matches(LINK)) return linkAt(active);
  const selection = document.getSelection();
  const link = linkAt(selection?.focusNode);
  // The selection stays in the text when a button beside it takes the focus.
  return selection && link && active.contains(link) && selectsOnly(link, selection.getRangeAt(0)) ? link : null;
}

// Whether no text outside the link is selected. The nodes don't tell: the editor
// starts a selection of the whole link at the end of the text before it.
function selectsOnly(link: HTMLElement, range: Range): boolean {
  const part = range.cloneRange();
  if (!link.contains(part.startContainer)) part.setStart(link, 0);
  if (!link.contains(part.endContainer)) part.setEnd(link, link.childNodes.length);
  return part.toString() === range.toString();
}

// Calls onLink with the link to show a card for, and with null to close it.
// Returns the function that stops watching.
export function watchLinks(onLink: (link: HTMLElement | null) => void): () => void {
  let hovered: HTMLElement | null = null;
  let focused: HTMLElement | null = null;
  // The addresses whose card was closed, by typing, Escape or a press on it. Each
  // stays closed until the pointer and the caret have both left its link.
  let closed: ReturnType<typeof address>[] = [];
  // The link of the open card, and the one of the card once the timer ends.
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
    // The editor draws a block again with new elements, and no pointer event says so.
    if (hovered && !hovered.isConnected) hovered = null;
    const wanted = [hovered, focused];
    closed = closed.filter((one) => wanted.some((link) => address(link) === one));
    const link = wanted.find((one) => one && !closed.includes(address(one))) ?? null;
    if (link === next) return;
    next = link;
    window.clearTimeout(timer);
    timer = window.setTimeout(show, link === null ? CLOSE_AFTER : shown ? 0 : OPEN_AFTER, link);
  }

  function close() {
    // After a tap no pointer rests on the link.
    if (touching) hovered = null;
    closed = [hovered, focused].map(address);
    if (next || shown) show(null);
  }

  const onPointer = (event: PointerEvent) => {
    touching = event.pointerType === 'touch';
    const link = onCard(event) ? shown : linkAt(event.target);
    // A touch puts the caret in the link, or is a tap that onClick answers. Until
    // then the card it is on, or whose link it is on, stays as it is.
    if (!touching) hovered = link;
    else if (!link || link !== shown) hovered = null;
    update();
  };
  const onLeave = (event: PointerEvent) => {
    // A touch leaves when the finger lifts, before its click.
    if (event.pointerType === 'touch') return;
    hovered = null;
    update();
  };
  // The card lies over the text below the link. A press on it moves it away and
  // leaves the caret where it is.
  const onPress = (event: MouseEvent) => {
    if (!onCard(event)) return;
    event.preventDefault();
    // The pointer is on the card, so no longer on the link.
    hovered = null;
    close();
  };
  const onFocus = () => {
    focused = focusedLink();
    update();
  };
  // A link in a body that is only read opens on a tap. The first tap shows
  // where it leads instead. The click of a key has detail 0.
  const onClick = (event: MouseEvent) => {
    const link = linkAt(event.target);
    if (!touching || event.detail === 0 || !link || link === shown || link.closest('[contenteditable="true"]')) return;
    event.preventDefault();
    hovered = link;
    closed = [];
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
  document.documentElement.addEventListener('pointerleave', onLeave, { signal });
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
