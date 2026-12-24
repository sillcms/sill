import { Autocomplete as BaseAutocomplete } from '@base-ui/react/autocomplete';
import { useQuery } from '@tanstack/react-query';
import { useRouter } from '@tanstack/react-router';
import { ArrowDown, ArrowRight, ArrowUp, CornerDownLeft, FileText, Image, Maximize2, Search, Settings, X } from 'lucide-react';
import { Fragment, useEffect, useState } from 'react';
import { contentModelQuery } from '../content-model';
import type { NavGroup } from '../nav';
import { Badge, Kbd, StageBadge } from '../ui/Badge';
import { Button, IconButton } from '../ui/Button';
import { Dialog, DialogClose } from '../ui/Overlay';
import { LoadError } from '../ui/Page';
import { type ShellCommand, useShellCommands } from './commands';
import { type SearchItem, searchItems, shellSearchQuery } from './search';
import './command-palette.css';

const shortcutLabel = typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform) ? '⌘K' : 'Ctrl K';

export function CommandPalette({ groups, lang }: { groups: NavGroup[]; lang: string | undefined }) {
  const [open, setOpen] = useState(false);
  const router = useRouter();

  useEffect(() => {
    function shortcut(event: KeyboardEvent) {
      if (event.defaultPrevented || event.isComposing || event.key.toLowerCase() !== 'k' || !(event.metaKey || event.ctrlKey)) return;
      if (!open && document.querySelector('[role="dialog"], [role="alertdialog"]')) return;
      event.preventDefault();
      setOpen((current) => !current);
    }
    document.addEventListener('keydown', shortcut);
    return () => document.removeEventListener('keydown', shortcut);
  }, [open]);

  return (
    <Dialog
      open={open}
      onOpenChange={setOpen}
      size="lg"
      title={<span className="visually-hidden">Search or run a command</span>}
      trigger={
        <Button size="sm" variant="ghost" className="shell-search" aria-label="Search or run a command">
          <Search size={16} aria-hidden />
          <span className="shell-search-label">Search…</span>
          <Kbd>{shortcutLabel}</Kbd>
        </Button>
      }
    >
      {open && (
        <PaletteResults
          groups={groups}
          lang={lang}
          onChoose={(href) => {
            setOpen(false);
            router.history.push(href);
          }}
          onCommand={(command) => {
            setOpen(false);
            command.run();
          }}
        />
      )}
    </Dialog>
  );
}

type PaletteCommandItem = {
  id: string;
  label: string;
  detail: string;
  group: 'Commands';
  lang?: undefined;
  status?: undefined;
  command: ShellCommand;
};
type PaletteItem = SearchItem | PaletteCommandItem;
const isCommandItem = (item: PaletteItem): item is PaletteCommandItem => 'command' in item;

function PaletteResults({ groups, lang, onChoose, onCommand }: { groups: NavGroup[]; lang: string | undefined; onChoose: (href: string) => void; onCommand: (command: ShellCommand) => void }) {
  const [input, setInput] = useState('');
  const [settled, setSettled] = useState('');
  const term = input.trim();
  useEffect(() => {
    const timer = setTimeout(() => setSettled(term), 200);
    return () => clearTimeout(timer);
  }, [term]);
  const query = useQuery({ ...shellSearchQuery(settled, lang), enabled: settled !== '' && term === settled && lang !== undefined });
  const { data: model } = useQuery(contentModelQuery);
  const waiting = term !== settled || (term !== '' && (lang === undefined || query.isPending));
  const results = searchItems(term === settled && term !== '' ? query.data : undefined, groups, term, model);
  const commands = useShellCommands().filter((command) => command.label.toLowerCase().includes(term.toLowerCase()));
  const items: PaletteItem[] = [
    ...commands.map((command) => ({ id: `command:${command.id}`, label: command.label, detail: command.detail, group: 'Commands' as const, command })),
    ...results,
  ];

  return (
    <div className="shell-command">
      <BaseAutocomplete.Root<PaletteItem>
        inline
        open
        autoHighlight="always"
        keepHighlight
        mode="none"
        items={items}
        filter={null}
        value={input}
        onValueChange={setInput}
        itemToStringValue={(item) => item.label}
      >
        <div className="shell-command-input">
          <Search size={18} aria-hidden />
          <BaseAutocomplete.Input aria-label="Search entries, media, settings and navigation" placeholder="Search or jump to…" />
          <DialogClose><IconButton label="Close search"><X size={16} aria-hidden /></IconButton></DialogClose>
        </div>
        <div className="shell-command-results" aria-busy={waiting}>
          {waiting && <p className="shell-command-state" role="status">Searching…</p>}
          {term === settled && term !== '' && query.isError && (
            <LoadError what="search results" onRetry={() => void query.refetch()} />
          )}
          {!waiting && !query.isError && term !== '' && items.length === 0 && (
            <p className="shell-command-state" role="status">No results. Try another title, slug or filename.</p>
          )}
          <BaseAutocomplete.List aria-label="Search results">
            {(item: PaletteItem, index: number) => {
              const Icon = isCommandItem(item) ? Maximize2 : item.group === 'Entries' ? FileText : item.group === 'Media' ? Image : item.group === 'Settings' ? Settings : ArrowRight;
              return (
                <Fragment key={item.id}>
                  {items[index - 1]?.group !== item.group && <div className="shell-command-group">{item.group}</div>}
                  <BaseAutocomplete.Item value={item} className={isCommandItem(item) ? 'shell-command-item shell-command-action' : 'shell-command-item'} onClick={() => (isCommandItem(item) ? onCommand(item.command) : onChoose(item.href))}>
                    <Icon size={16} className="shell-command-icon" aria-hidden />
                    <span className="shell-command-copy">
                      <span dir="auto" lang={item.lang} title={item.label}>{item.label}</span>
                      <small>{item.detail}</small>
                    </span>
                    {item.status && (
                      <span className="shell-command-status">
                        {item.status === 'idea' || item.status === 'draft' || item.status === 'review' || item.status === 'published'
                          ? <StageBadge stage={item.status} /> : <Badge>{item.status.replaceAll('_', ' ')}</Badge>}
                      </span>
                    )}
                    <CornerDownLeft size={14} className="shell-command-enter" aria-hidden />
                  </BaseAutocomplete.Item>
                </Fragment>
              );
            }}
          </BaseAutocomplete.List>
        </div>
      </BaseAutocomplete.Root>
      <div className="shell-command-footer">
        <span><ArrowUp size={12} aria-hidden /><ArrowDown size={12} aria-hidden /> Move</span>
        <span><CornerDownLeft size={12} aria-hidden /> Open</span>
        <span><Kbd>Esc</Kbd> Close</span>
      </div>
    </div>
  );
}
