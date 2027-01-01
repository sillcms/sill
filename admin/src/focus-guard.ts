// Base UI ends a dialog with a marker and moves the focus from there back inside
// one frame later. A second Tab within that frame would go on to the page behind
// the dialog, so the marker ignores it. Returns a function that stops this.
export function holdTabAtDialogEdge(doc: Document): () => void {
  const hold = (event: KeyboardEvent) => {
    if (event.key === 'Tab' && doc.activeElement?.matches('[data-base-ui-focus-guard][data-type="inside"]')) {
      event.preventDefault();
    }
  };
  doc.addEventListener('keydown', hold, true);
  return () => doc.removeEventListener('keydown', hold, true);
}
