// The site's writing brief, from the settings; nothing while it is empty.
export function WritingBrief({ text }: { text: string | undefined }) {
  if (!text) return null;
  return (
    <details className="ed-brief">
      <summary>Writing brief</summary>
      <p dir="auto">{text}</p>
    </details>
  );
}
