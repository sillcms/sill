import { Link, useNavigate } from '@tanstack/react-router';
import { Bot, Braces, Languages, ListChecks, Palette, Rocket, Search, Settings2, Timer } from 'lucide-react';
import type { ReactNode } from 'react';
import { settingsSections } from './settings-sections';
import { Select } from './ui/Select';
import './settings-layout.css';

const icons = { general: Settings2, theme: Palette, languages: Languages, globals: Braces, seo: Search, editorial: ListChecks, publishing: Rocket, cache: Timer, agents: Bot };

export function SettingsLayout({ active, children }: { active: typeof settingsSections[number]['id']; children: ReactNode }) {
  const navigate = useNavigate();
  return (
    <div className="st-layout">
      <nav aria-label="Site settings sections" className="st-nav">
        {settingsSections.map((section) => {
          const Icon = icons[section.id];
          return (
            <Link
              key={section.id}
              to={section.to}
              activeOptions={{ exact: true }}
              aria-current={active === section.id ? 'page' : undefined}
              className={`st-nav-link${active === section.id ? ' st-nav-current' : ''}`}
            >
              <Icon size={16} aria-hidden />
              {section.label}
            </Link>
          );
        })}
      </nav>
      <nav aria-label="Choose a site settings section" className="st-mobile-nav">
        <Select
          label="Settings section"
          value={active}
          options={settingsSections.map((section) => ({ value: section.id, label: section.label }))}
          onValueChange={(id) => {
            const section = settingsSections.find((item) => item.id === id);
            if (section) void navigate({ to: section.to });
          }}
        />
      </nav>
      <div className="st-content" data-screen-body>{children}</div>
    </div>
  );
}
