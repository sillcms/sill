// The top bar's height depends on how its buttons wrap, which CSS can't read.
// What sticks below the bar uses --shell-top-h, with one row (56px) as the fallback.
export function shareBarHeight(bar: HTMLElement): () => void {
  const root = document.documentElement.style;
  const share = () => root.setProperty('--shell-top-h', `${bar.offsetHeight}px`);
  const observer = typeof ResizeObserver === 'undefined' ? undefined : new ResizeObserver(share);
  share();
  observer?.observe(bar);
  return () => {
    observer?.disconnect();
    root.removeProperty('--shell-top-h');
  };
}
