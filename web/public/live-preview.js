// The editor's live preview pane asks its frame to reload after each change.
// A reload keeps the scroll position, which a new address would lose. The frame
// answers first, so the pane knows this page is listening and stops asking.
window.addEventListener("message", (event) => {
  if (event.source !== window.parent || event.data !== "sill:live-preview:reload") return;
  window.parent.postMessage("sill:live-preview:ack", "*");
  location.reload();
});
