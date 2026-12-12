// focusCurrentCrumb moves focus to the open folder's crumb. Opening a
// subfolder replaces the list holding the button that had focus, so without
// this focus drops to the page and a screen reader announces nothing.
export function focusCurrentCrumb(nav: Pick<ParentNode, 'querySelector'> | null) {
  nav?.querySelector<HTMLElement>('[aria-current="location"]')?.focus();
}
