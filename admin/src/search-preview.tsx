import './search-preview.css';

// How a search engine lists the page: address, title and description. The
// editor's SEO tab and the Agents screen's previews both draw it.
export function SearchPreview({ labelledBy, path, title, description }: { labelledBy: string; path: string; title: string; description: string }) {
  return (
    <div className="ed-serp" aria-labelledby={labelledBy} role="group">
      <span className="ed-serp-path">{path}</span>
      <span className="ed-serp-title">{title}</span>
      <span className="ed-serp-desc">{description}</span>
    </div>
  );
}
