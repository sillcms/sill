// Only the faces the design system uses, self-hosted so no request leaves the admin: Geist
// 400/500/600 for UI text, Geist Mono 400/500 for code, paths and eyebrows, and Newsreader for
// display headings. Per-weight files carry unicode-range on each subset; Fontsource's
// subset-specific files omit it. Newsreader is the variable build with the optical-size axis, so
// a 40px title gets the display cut; the italic covers emphasis in entry text.
import '@fontsource/geist/400.css';
import '@fontsource/geist/500.css';
import '@fontsource/geist/600.css';
import '@fontsource/geist-mono/400.css';
import '@fontsource/geist-mono/500.css';
import '@fontsource-variable/newsreader/opsz.css';
import '@fontsource-variable/newsreader/opsz-italic.css';
