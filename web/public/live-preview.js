// The editor's live preview pane asks its frame to reload after each change.
// A reload keeps the scroll position, which a new address would lose.
window.addEventListener("message", (event) => {
  if (event.source === window.parent && event.data === "sill:live-preview:reload") location.reload();
});
