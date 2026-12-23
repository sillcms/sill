import { DynamicIcon, iconNames } from 'lucide-react/dynamic';
import type { ReactElement } from 'react';

// The icon a content type names in the code. The API checks only that the name
// is kebab case, so one that Lucide does not have shows the fallback.
export default function LucideIconByName({ name, fallback, className }: { name: string; fallback: ReactElement; className?: string }) {
  const known = iconNames.find((n) => n === name);
  if (!known) return fallback;
  return <DynamicIcon name={known} size={16} className={className} aria-hidden fallback={() => fallback} />;
}
