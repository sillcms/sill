// Matches the key read by the pre-paint script in the theme layout.
const STORAGE_KEY = "color-scheme";

export type Scheme = "light" | "dark";

export function parseScheme(value: string | null): Scheme | null {
  return value === "light" || value === "dark" ? value : null;
}

// Returns what to store after a toggle: null when the new scheme equals the
// system one, so the page keeps following the system after it changes.
export function toggledScheme(metaContent: string, systemDark: boolean): Scheme | null {
  const current = metaContent === "dark" || (metaContent === "light dark" && systemDark) ? "dark" : "light";
  const target: Scheme = current === "dark" ? "light" : "dark";
  return target === (systemDark ? "dark" : "light") ? null : target;
}

function readStored(): Scheme | null {
  try {
    return parseScheme(localStorage.getItem(STORAGE_KEY));
  } catch {
    return null;
  }
}

function writeStored(value: Scheme | null) {
  try {
    if (value) localStorage.setItem(STORAGE_KEY, value);
    else localStorage.removeItem(STORAGE_KEY);
  } catch {}
}

export function initThemeToggles() {
  const meta = document.querySelector('meta[name="color-scheme"]');
  if (!(meta instanceof HTMLMetaElement)) return;
  const system = matchMedia("(prefers-color-scheme: dark)");
  const apply = () => {
    meta.content = readStored() ?? "light dark";
  };
  for (const button of document.querySelectorAll<HTMLButtonElement>("button[data-theme-toggle]")) {
    button.addEventListener("click", () => {
      writeStored(toggledScheme(meta.content, system.matches));
      apply();
    });
  }
  system.addEventListener("change", () => {
    if (!readStored()) apply();
  });
  window.addEventListener("storage", (event) => {
    if (event.key === STORAGE_KEY) apply();
  });
}
