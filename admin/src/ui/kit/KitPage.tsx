import {
  ArrowUpDown,
  Check,
  CircleAlert,
  CircleCheck,
  Copy,
  CopyPlus,
  Ellipsis,
  EyeOff,
  Eye,
  FolderInput,
  Inbox,
  Pencil,
  Plus,
  Search,
  Send,
  Trash2,
  TriangleAlert,
  Unlink,
  X,
  ChevronDown,
  ChevronRight,
  ArrowRight,
} from 'lucide-react';
import { type ReactNode, useEffect, useState } from 'react';
import { showToast } from '../../toast';
import { Avatar, AgentAvatar, AgentName } from '../Avatar';
import { Badge, Chip, FilterPill, Kbd, type Stage, StageBadge } from '../Badge';
import { Button, IconButton } from '../Button';
import { Checkbox, Radio, RadioCard, RadioGroup, Segmented, Switch } from '../Choice';
import { Combobox, type ComboItem } from '../Combobox';
import { DateTimePicker } from '../DateTimePicker';
import { Field, Input, Textarea } from '../Field';
import {
  Menu,
  MenuCheckboxItem,
  MenuGroup,
  MenuItem,
  MenuRadioGroup,
  MenuRadioItem,
  MenuRowContent,
  MenuSeparator,
} from '../Menu';
import { Dialog, DialogClose, type DialogSize, Popover, Tooltip } from '../Overlay';
import { NumberField, Slider } from '../Range';
import { Select } from '../Select';
import { Pagination, SortHeader, Table } from '../Table';
import { Tabs } from '../Tabs';
import { cx } from '../cx';
import { iconSet } from './icons';
import './kit.css';

export type KitSheet = 'foundations' | 'forms' | 'data' | 'overlays';
export type KitTheme = 'light' | 'dark';

const sheets: Array<{ id: KitSheet; title: string }> = [
  { id: 'foundations', title: 'Foundations' },
  { id: 'forms', title: 'Forms' },
  { id: 'data', title: 'Data' },
  { id: 'overlays', title: 'Overlays' },
];

function useDocumentTheme(theme: KitTheme) {
  useEffect(() => {
    const root = document.documentElement;
    root.dataset.theme = theme;
    return () => {
      delete root.dataset.theme;
    };
  }, [theme]);
}

// Each sheet mirrors one board of the admin design (Foundations, Kit-Forms, Kit-Data,
// Kit-Overlays), so the two can be compared side by side. ?sheet= shows one alone.
export default function KitPage({ sheet, theme }: { sheet?: KitSheet | undefined; theme: KitTheme }) {
  useDocumentTheme(theme);
  if (sheet) return <SheetView sheet={sheet} theme={theme} />;
  return (
    <div className="kit">
      <header className="kit-head">
        <div>
          <h1 className="kit-title">Admin kit</h1>
          <p className="ui-help">Development only. Every styled component, on the design tokens.</p>
        </div>
        <nav className="kit-nav" aria-label="Kit sheets">
          {sheets.map((s) => (
            <a key={s.id} href={`/_kit?sheet=${s.id}&theme=${theme}`}>
              {s.title}
            </a>
          ))}
          <a href={`/_kit?theme=${theme === 'dark' ? 'light' : 'dark'}`}>{theme === 'dark' ? 'Light' : 'Dark'}</a>
        </nav>
      </header>
      <LiveOverlays />
      {sheets.map((s) => (
        <SheetView key={s.id} sheet={s.id} theme={theme} />
      ))}
    </div>
  );
}

function SheetView({ sheet, theme }: { sheet: KitSheet; theme: KitTheme }) {
  switch (sheet) {
    case 'foundations':
      return <FoundationsSheet theme={theme} />;
    case 'forms':
      return <FormsSheet />;
    case 'data':
      return <DataSheet />;
    case 'overlays':
      return <OverlaysSheet />;
  }
}

function Cap({ children }: { children: ReactNode }) {
  return <h2 className="kit-cap">{children}</h2>;
}

function Cell({
  title,
  wide,
  className,
  children,
}: {
  title: string;
  wide?: boolean;
  className?: string;
  children: ReactNode;
}) {
  return (
    <section className={cx('kit-cell', wide && 'kit-wide', className)}>
      <Cap>{title}</Cap>
      {children}
    </section>
  );
}

// An open popup drawn in place under its trigger, with the same classes and row
// component as the live one, so every open state is visible at once.
function OpenList({ wide, width, children }: { wide?: boolean; width?: '220' | '240'; children: ReactNode }) {
  return (
    <div className={cx('ui-menu kit-open', wide && 'kit-open-wide', width && `kit-w-${width}`)} aria-hidden>
      {children}
    </div>
  );
}

function Row({ hi, danger, children }: { hi?: boolean; danger?: boolean; children: ReactNode }) {
  return (
    <div className={cx('ui-mi', danger && 'ui-mi-danger')} {...(hi && { 'data-highlighted': '' })}>
      {children}
    </div>
  );
}

function StaticCheck({ on }: { on?: boolean }) {
  return (
    <span className="ui-ck" {...(on && { 'data-checked': '' })}>
      {on && <Check size={12} strokeWidth={3} className="ui-icon" />}
    </span>
  );
}

function StaticRadio({ on }: { on?: boolean }) {
  return (
    <span className="ui-radio" {...(on && { 'data-checked': '' })}>
      {on && <span className="ui-radio-dot" />}
    </span>
  );
}

const tick = (
  <span className="ui-mi-tick">
    <Check size={16} className="ui-icon" />
  </span>
);

/* Foundations */

const neutrals: Record<KitTheme, Array<{ name: string; hex: string; swatch: string }>> = {
  light: [
    { name: 'Background', hex: '#ffffff', swatch: 'bg' },
    { name: 'Sidebar', hex: '#fafafa', swatch: 'side' },
    { name: 'Muted', hex: '#f5f5f5', swatch: 'muted' },
    { name: 'Border', hex: '#e5e5e5', swatch: 'line' },
    { name: 'Icon', hex: '#a3a3a3', swatch: 'icon' },
    { name: 'Muted text', hex: '#737373', swatch: 'mut' },
    { name: 'Body', hex: '#404040', swatch: 'ink2' },
    { name: 'Foreground', hex: '#171717', swatch: 'ink' },
  ],
  dark: [
    { name: 'Page', hex: '#1e1e1f', swatch: 'page' },
    { name: 'Panel', hex: '#262628', swatch: 'bg' },
    { name: 'Sidebar', hex: '#1b1b1c', swatch: 'side' },
    { name: 'Raised', hex: '#2f2f31', swatch: 'muted' },
    { name: 'Icon', hex: '#8f8d88', swatch: 'icon' },
    { name: 'Muted text', hex: '#a8a6a1', swatch: 'mut' },
    { name: 'Body', hex: '#d6d4cf', swatch: 'ink2' },
    { name: 'Foreground', hex: '#eceae6', swatch: 'ink' },
  ],
};

const ringHex: Record<KitTheme, string> = { light: '#737373', dark: '#c0beb9' };

function FoundationsSheet({ theme }: { theme: KitTheme }) {
  return (
    <div className="kit-found">
      <section className="kit-fsec">
        <h2 className="kit-fcap">Neutrals</h2>
        <div className="kit-swatches">
          {neutrals[theme].map((n) => (
            <div key={n.name} className="kit-swatch">
              <div className={`kit-chip kit-chip-${n.swatch}`} />
              <span className="kit-xs kit-m">{n.name}</span>
              <span className="kit-mono kit-xs kit-mut">{n.hex}</span>
            </div>
          ))}
        </div>
      </section>
      <section className="kit-fsec">
        <h2 className="kit-fcap">Workflow stages and status</h2>
        <div className="kit-row">
          <StageBadge stage="idea" />
          <StageBadge stage="draft" />
          <StageBadge stage="review" />
          <StageBadge stage="published" />
        </div>
        <div className="kit-row">
          <Badge tone="err">Error</Badge>
          <Badge tone="warn">Warning</Badge>
          <Badge tone="ok">Success</Badge>
          <Badge tone="info">Info</Badge>
        </div>
        <p className="kit-note">
          Colour only where it means something. Each stage keeps its own hue everywhere: list, board, filters, the task
          chip. A dot and a word always go together, never colour alone. Text on tints passes 4.5:1.
        </p>
      </section>
      <section className="kit-fsec kit-type">
        <h2 className="kit-fcap">Type</h2>
        <div className="kit-serif-xl">Your words, in serif</div>
        <div className="kit-serif-body">
          Newsreader for page titles, and for entry titles and body text in the editor and review, so writers always know which part is
          the page.
        </div>
        <div className="kit-page-title">Page title · Newsreader 22 regular</div>
        <div className="kit-ink2">Interface text · Geist 14 regular, 12 px is the floor</div>
        <div className="kit-mono kit-ink2">/posts/winter-menu · Geist Mono for slugs and paths</div>
      </section>
      <section className="kit-fsec">
        <h2 className="kit-fcap">Controls</h2>
        <div className="kit-row">
          <Button variant="primary">Primary</Button>
          <Button>Secondary</Button>
          <Button variant="ghost">Ghost</Button>
          <Button variant="success">
            <Check size={14} strokeWidth={2.5} className="ui-icon" aria-hidden />
            Sent for review
          </Button>
          <Button variant="danger">
            <Trash2 size={14} className="ui-icon" aria-hidden />
            Delete
          </Button>
        </div>
        <div className="kit-row kit-gap-10">
          <Button className="kit-fv">Keyboard focus</Button>
          <span className="kit-xs kit-mut">
            3 px ring on :focus-visible, {ringHex[theme]} (3:1 or better against the page)
          </span>
        </div>
        <div className="kit-radii">
          {(
            [
              ['sm', 6],
              ['md', 8],
              ['lg', 10],
              ['xl', 14],
            ] as const
          ).map(([name, px]) => (
            <div key={name} className="kit-radius">
              <div className={`kit-rsq kit-r-${name}`} />
              <span className="kit-xs kit-mut">
                {name} {px}
              </span>
            </div>
          ))}
        </div>
        <p className="kit-note">
          Hairline borders do the work. Shadows only on floating things: menus, popovers, dialogs, a dragged card.
          Lucide icons at 16 px, stroke 2.
        </p>
      </section>
    </div>
  );
}

/* Forms */

const roles = [
  { value: 'admin', label: 'Admin', meta: 'Everything' },
  { value: 'editor', label: 'Editor', meta: 'Publishes' },
  { value: 'writer', label: 'Writer', meta: 'Drafts' },
  { value: 'reviewer', label: 'Reviewer', meta: 'Approves' },
];

const stageFilter: Array<{ stage: Stage; count: number }> = [
  { stage: 'idea', count: 6 },
  { stage: 'draft', count: 14 },
  { stage: 'review', count: 3 },
  { stage: 'published', count: 25 },
];

function FormsSheet() {
  const [date, setDate] = useState('2026-12-12T18:00');
  const [tags, setTags] = useState<ComboItem[]>([
    { value: 'menu', label: 'Menu', meta: '8 posts' },
    { value: 'seasonal', label: 'Seasonal', meta: '14 posts' },
    { value: 'seafood', label: 'Seafood', meta: '3 posts' },
  ]);
  const [chosen, setChosen] = useState(['menu']);
  const [stages, setStages] = useState(['draft', 'review']);
  const [sort, setSort] = useState('updated');
  const [order, setOrder] = useState('newest');
  const [about, setAbout] = useState('Slow braises, root vegetables and bread baked twice a day.');
  const toggle = (list: string[], id: string, on: boolean) => (on ? [...list, id] : list.filter((x) => x !== id));
  const stageWords = stageFilter
    .filter((s) => stages.includes(s.stage))
    .map((s) => s.stage[0]?.toUpperCase() + s.stage.slice(1));

  return (
    <div className="kit-sheet kit-cols-3">
      <Cell title="Text input and textarea">
        <div className="kit-col">
          <Field label="Default" description="Helper text says what the field controls.">
            <Input placeholder="Café Lune" />
          </Field>
          <Field label="Focused">
            <Input defaultValue="Winter menu" className="kit-fv" />
          </Field>
          <Field label="With an error" error="Slugs use lowercase letters, numbers and dashes.">
            <Input defaultValue="winter menu" />
          </Field>
          <Field label="Disabled" disabled>
            <Input defaultValue="cafelune.example" />
          </Field>
          <Field label="Textarea" count={{ length: about.length, max: 160 }}>
            <Textarea value={about} onChange={(e) => setAbout(e.target.value)} />
          </Field>
        </div>
      </Cell>

      <Cell title="Select (Base UI Select)">
        <div className="kit-h-230">
          <div className="kit-anchor">
            <Select label="Select" options={roles} defaultValue="editor" />
            <OpenList wide>
              {roles.map((r) => (
                <Row key={r.value} hi={r.value === 'editor'}>
                  <MenuRowContent meta={r.meta} {...(r.value === 'editor' && { tick })}>
                    {r.label}
                  </MenuRowContent>
                </Row>
              ))}
            </OpenList>
          </div>
        </div>
      </Cell>

      <Cell title="Combobox with create (Base UI Combobox)">
        <div className="kit-h-200">
          <div className="kit-anchor kit-fv-within">
            <Combobox
              label="Combobox"
              items={tags}
              value={chosen}
              onValueChange={setChosen}
              createNoun="tag"
              onCreate={(text) => {
                const value = text.toLocaleLowerCase().replace(/\s+/g, '-');
                setTags((now) => [...now, { value, label: text, meta: 'new' }]);
                setChosen((now) => [...now, value]);
              }}
            />
            <OpenList wide>
              <Row hi>
                <MenuRowContent meta="14 posts">
                  Sea<b>son</b>al
                </MenuRowContent>
              </Row>
              <Row>
                <MenuRowContent meta="3 posts">
                  <b>Sea</b>food
                </MenuRowContent>
              </Row>
              <hr className="ui-msep" />
              <Row>
                <MenuRowContent lead={<Plus size={15} className="ui-icon" />}>Create tag “sea”</MenuRowContent>
              </Row>
            </OpenList>
          </div>
        </div>
      </Cell>

      <Cell title="Checkbox, switch, radio">
        <div className="kit-col kit-gap-10">
          <span className="ui-label">Checkbox</span>
          <Checkbox defaultChecked>Show in menu</Checkbox>
          <Checkbox>Pin to top</Checkbox>
          <Checkbox disabled>Disabled</Checkbox>
          <span className="ui-label kit-mt-8">Switch</span>
          <Switch defaultChecked>Allow comments</Switch>
          <Switch>Hide from search</Switch>
          <Switch defaultChecked disabled>
            Disabled
          </Switch>
          <span className="ui-label kit-mt-8">Radio</span>
          <RadioGroup label="Access" defaultValue="read">
            <Radio value="read">Read</Radio>
            <Radio value="write">Read and write</Radio>
          </RadioGroup>
        </div>
      </Cell>

      <Cell title="Date and time picker (Popover + Calendar)" className="kit-h-420">
        <DateTimePicker label="Date and time" value={date} onChange={setDate} timeZone="Asia/Jerusalem" />
      </Cell>

      <Cell title="Number field and slider">
        <div className="kit-col kit-gap-18">
          <NumberField
            label="Number field"
            defaultValue={6}
            min={1}
            max={24}
            description="Posts per page on the blog, 1 to 24."
          />
          <Slider
            label="Slider (Base UI Slider)"
            defaultValue={80}
            min={40}
            max={100}
            format={{ style: 'unit', unit: 'percent' }}
            description="Image quality for uploads. Lower is smaller and faster."
          />
        </div>
      </Cell>

      <Cell title="Radio cards">
        <RadioGroup label="Who can see it" defaultValue="public">
          <RadioCard value="public" title="Public" description="Anyone on cafelune.example can read it." />
          <RadioCard value="link" title="Link only" description="Hidden from menus and search; the link works." />
          <RadioCard value="admins" title="Admins only" description="Only signed-in people see it." />
        </RadioGroup>
      </Cell>

      <Cell title="Choices inside menus (Base UI Menu checkbox and radio items)" className="kit-span-2">
        <div className="kit-row kit-gap-24 kit-top">
          <div className="kit-h-296 kit-w-240">
            <div className="kit-anchor kit-inline">
              <Menu label="Stage" trigger={<FilterPill label="Stage" value={stageWords.join(', ')} />}>
                <MenuGroup label="Stage">
                  {stageFilter.map(({ stage: s, count }) => (
                    <MenuCheckboxItem
                      key={s}
                      checked={stages.includes(s)}
                      onCheckedChange={(on) => setStages((now) => toggle(now, s, on))}
                      meta={count}
                    >
                      <StageBadge stage={s} />
                    </MenuCheckboxItem>
                  ))}
                </MenuGroup>
                <MenuSeparator />
                <MenuItem icon={<X size={15} className="ui-icon" />} onClick={() => setStages([])}>
                  Clear filter
                </MenuItem>
              </Menu>
              <OpenList width="240">
                <div className="ui-mh">Stage</div>
                {stageFilter.map(({ stage: s, count }) => (
                  <Row key={s} hi={s === 'draft'}>
                    <StaticCheck on={stages.includes(s)} />
                    <MenuRowContent meta={count}>
                      <StageBadge stage={s} />
                    </MenuRowContent>
                  </Row>
                ))}
                <hr className="ui-msep" />
                <Row>
                  <MenuRowContent lead={<X size={15} className="ui-icon" />}>Clear filter</MenuRowContent>
                </Row>
              </OpenList>
            </div>
          </div>
          <div className="kit-h-296 kit-w-220">
            <div className="kit-anchor kit-inline">
              <Menu
                label="Sort"
                trigger={
                  <Button size="sm">
                    <ArrowUpDown size={14} className="ui-icon" aria-hidden />
                    Last updated
                    <ChevronDown size={13} className="ui-icon" aria-hidden />
                  </Button>
                }
              >
                <MenuRadioGroup label="Sort by" value={sort} onValueChange={setSort}>
                  <MenuRadioItem value="updated">Last updated</MenuRadioItem>
                  <MenuRadioItem value="title">Title</MenuRadioItem>
                  <MenuRadioItem value="published">Publish date</MenuRadioItem>
                </MenuRadioGroup>
                <MenuSeparator />
                <MenuRadioGroup label="Order" value={order} onValueChange={setOrder}>
                  <MenuRadioItem value="newest" indicator="tick">
                    Newest first
                  </MenuRadioItem>
                  <MenuRadioItem value="oldest" indicator="tick">
                    Oldest first
                  </MenuRadioItem>
                </MenuRadioGroup>
              </Menu>
              <OpenList width="220">
                <div className="ui-mh">Sort by</div>
                {[
                  ['updated', 'Last updated'],
                  ['title', 'Title'],
                  ['published', 'Publish date'],
                ].map(([value, label]) => (
                  <Row key={value} hi={value === 'updated'}>
                    <StaticRadio on={value === sort} />
                    <MenuRowContent>{label}</MenuRowContent>
                  </Row>
                ))}
                <hr className="ui-msep" />
                <div className="ui-mh">Order</div>
                <Row>
                  <MenuRowContent {...(order === 'newest' && { tick })}>Newest first</MenuRowContent>
                </Row>
                <Row>
                  <MenuRowContent {...(order === 'oldest' && { tick })}>Oldest first</MenuRowContent>
                </Row>
              </OpenList>
            </div>
          </div>
        </div>
        <p className="ui-help">
          Multi-select filters use checkbox rows with counts; single choices use radio or tick rows. Every row is
          kit.mitem: indicator, label, meta on one line.
        </p>
      </Cell>
    </div>
  );
}

/* Data */

const spacing: Array<[number, string]> = [
  [2, 'hairline gaps'],
  [4, 'icon to text in chips'],
  [6, 'label to control'],
  [8, 'controls in a row'],
  [12, 'cards in a row'],
  [16, 'card padding'],
  [20, 'dialog padding'],
  [24, 'page sections'],
  [32, 'settings nav to content'],
  [48, 'editor gutters'],
];

const motion: Array<[string, string, string, string]> = [
  ['Menus, popovers, tooltips', '120 ms', 'ease-out', 'Fade only'],
  ['Dialogs open / close', '180 / 120 ms', '0.22, 1, 0.36, 1', 'Fade only'],
  ['Switch thumb, segmented', '200 ms', '0.22, 0.8, 0.24, 1', 'Snap'],
  ['Board card lift on drag', '160 ms', '0.22, 1, 0.36, 1', 'No tilt or scale'],
  ['Cards making room', '240 ms', '0.22, 0.8, 0.24, 1', 'Snap'],
  ['Route progress bar', 'until loaded', 'linear', 'Static bar, no sweep'],
  ['Button success state', 'holds 2 s', '—', 'Same, it is text'],
  ['Toasts', '200 ms in', 'ease-out', 'Fade only'],
];

function DataSheet() {
  const rows: Array<{ id: string; name: string; stage: Stage; updated: string }> = [
    { id: 'spring', name: 'Spring opening hours', stage: 'published', updated: '2 min ago' },
    { id: 'suppliers', name: 'How we choose our suppliers', stage: 'review', updated: '1 h ago' },
    { id: 'winter', name: 'Winter menu is here', stage: 'draft', updated: '3 h ago' },
  ];
  const [selected, setSelected] = useState(['suppliers']);
  const [nameSort, setNameSort] = useState<'ascending' | 'descending'>('descending');
  const [page, setPage] = useState(2);
  const [smallPage, setSmallPage] = useState(1);
  const toggleRow = (id: string) =>
    setSelected((now) => (now.includes(id) ? now.filter((x) => x !== id) : [...now, id]));
  const allSelected = selected.length === rows.length;

  return (
    <div className="kit-sheet kit-cols-2">
      <Cell title="Table">
        <Table label="Entries">
          <thead>
            <tr>
              <th className="kit-ck">
                <Checkbox checked={allSelected} onCheckedChange={(on) => setSelected(on ? rows.map((r) => r.id) : [])}>
                  <span className="ui-sr">Select all</span>
                </Checkbox>
              </th>
              <SortHeader
                sorted={nameSort}
                onSort={() => setNameSort((s) => (s === 'ascending' ? 'descending' : 'ascending'))}
              >
                Name
              </SortHeader>
              <th>Stage</th>
              <th className="ui-num">Updated</th>
              <th>
                <span className="ui-sr">Actions</span>
              </th>
            </tr>
          </thead>
          <tbody>
            {rows.map((row) => (
              <tr key={row.id} aria-selected={selected.includes(row.id)}>
                <td className="kit-ck">
                  <Checkbox checked={selected.includes(row.id)} onCheckedChange={() => toggleRow(row.id)}>
                    <span className="ui-sr">Select {row.name}</span>
                  </Checkbox>
                </td>
                <td className="kit-m">{row.name}</td>
                <td>
                  <StageBadge stage={row.stage} />
                </td>
                <td className="ui-num kit-mut">{row.updated}</td>
                <td className="kit-act">
                  <IconButton label={`Actions for ${row.name}`}>
                    <Ellipsis size={16} className="ui-icon" aria-hidden />
                  </IconButton>
                </td>
              </tr>
            ))}
          </tbody>
        </Table>
        <p className="ui-help kit-mt-6">
          Rows 44–52 px, hairline separators, header on the sidebar tint, sort chevron only on the sorted column,
          selected row on muted. Row actions in ⋯.
        </p>
      </Cell>

      <Cell title="Pagination">
        <div className="kit-col kit-gap-12">
          <Pagination page={page} perPage={50} total={284} onPageChange={setPage} />
          <Pagination page={smallPage} perPage={8} total={48} onPageChange={setSmallPage} compact />
          <div className="kit-row kit-rpp-row">
            <Select
              label="Rows per page"
              options={[
                { value: '50', label: '50' },
                { value: '100', label: '100' },
              ]}
              defaultValue="50"
              className="kit-rpp"
            />
            <span>Lists show 50 by default, 100 at most.</span>
          </div>
        </div>
      </Cell>

      <Cell title="Icon set used in the admin" wide>
        <div className="kit-icons">
          {iconSet.map(([name, Icon]) => (
            <div key={name} className="kit-icon">
              <Icon size={18} className="ui-icon" aria-hidden />
              <span>{name}</span>
            </div>
          ))}
        </div>
        <p className="ui-help kit-mt-6">
          Lucide (ISC). 16 px in controls, 14 px in dense rows, 20 px in empty states; stroke 2; colour from text. Icons
          that carry meaning get a label.
        </p>
      </Cell>

      <Cell title="Spacing scale (px)">
        <div className="kit-card kit-spacing">
          {spacing.map(([px, use]) => (
            <div key={px} className="kit-row kit-gap-12">
              <span className="kit-mono kit-xs kit-mut kit-w-36">{px}</span>
              <span className={`kit-bar kit-bar-${px}`} />
              <span className="kit-xs kit-sub">{use}</span>
            </div>
          ))}
        </div>
      </Cell>

      <Cell title="Motion">
        <Table label="Motion">
          <thead>
            <tr>
              <th>What</th>
              <th>Duration</th>
              <th>Easing</th>
              <th>Reduced motion</th>
            </tr>
          </thead>
          <tbody>
            {motion.map(([what, duration, easing, reduced]) => (
              <tr key={what}>
                <td>{what}</td>
                <td className="kit-mono kit-xs">{duration}</td>
                <td className="kit-mono kit-xs">{easing}</td>
                <td className="kit-sm kit-sub">{reduced}</td>
              </tr>
            ))}
          </tbody>
        </Table>
      </Cell>
    </div>
  );
}

/* Overlays */

function MenuSpecimen({ title, children }: { title: string; children: ReactNode }) {
  return (
    <div className="kit-specimen">
      <span className="kit-xs kit-sub kit-m">{title}</span>
      <div className="ui-menu kit-w-230" aria-hidden>
        {children}
      </div>
    </div>
  );
}

function OverlaysSheet() {
  return (
    <div className="kit-sheet kit-cols-3">
      <Cell title="Menu (Base UI Menu), opened from its trigger">
        <div className="kit-h-240">
          <div className="kit-anchor kit-inline">
            <Menu
              label="Post actions"
              trigger={
                <IconButton label="Actions for Winter menu is here" bordered>
                  <Ellipsis size={16} className="ui-icon" aria-hidden />
                </IconButton>
              }
            >
              <MenuItem icon={<Pencil size={15} className="ui-icon" />} shortcut="E">
                Edit
              </MenuItem>
              <MenuItem icon={<Eye size={15} className="ui-icon" />} shortcut="P">
                Preview
              </MenuItem>
              <MenuItem icon={<CopyPlus size={15} className="ui-icon" />} shortcut="⌘D">
                Duplicate
              </MenuItem>
              <MenuItem icon={<FolderInput size={15} className="ui-icon" />}>Move to…</MenuItem>
              <MenuSeparator />
              <MenuItem icon={<Trash2 size={15} className="ui-icon" />} danger>
                Delete…
              </MenuItem>
            </Menu>
            <OpenList width="240">
              <Row>
                <MenuRowContent lead={<Pencil size={15} className="ui-icon" />} shortcut="E">
                  Edit
                </MenuRowContent>
              </Row>
              <Row hi>
                <MenuRowContent lead={<Eye size={15} className="ui-icon" />} shortcut="P">
                  Preview
                </MenuRowContent>
              </Row>
              <Row>
                <MenuRowContent lead={<Copy size={15} className="ui-icon" />} shortcut="⌘D">
                  Duplicate
                </MenuRowContent>
              </Row>
              <Row>
                <MenuRowContent
                  lead={<ArrowRight size={15} className="ui-icon" />}
                  meta={<ChevronRight size={14} className="ui-icon" />}
                >
                  Move to…
                </MenuRowContent>
              </Row>
              <hr className="ui-msep" />
              <Row danger>
                <MenuRowContent lead={<Trash2 size={15} className="ui-icon" />}>Delete…</MenuRowContent>
              </Row>
            </OpenList>
          </div>
        </div>
      </Cell>

      <Cell title="Tooltip and broken-link hint">
        <div className="kit-col kit-start">
          <div className="kit-tipdemo">
            <div className="ui-tip">Copy link</div>
            <Tooltip content="Copy link">
              <IconButton label="Copy link" bordered>
                <Copy size={16} className="ui-icon" aria-hidden />
              </IconButton>
            </Tooltip>
          </div>
          <div className="kit-col kit-gap-6">
            <span className="kit-row kit-gap-6 kit-sm">
              <a href="#broken" className="kit-broken">
                our menu
              </a>
              <Unlink size={14} className="ui-icon kit-mut" aria-hidden />
            </span>
            <div className="ui-tip">Broken link: /menu-2025 no longer exists</div>
          </div>
          <p className="ui-help">
            Tooltips label icon-only buttons and appear after 500 ms on hover and at once on focus. Never the only place
            for important text.
          </p>
        </div>
      </Cell>

      <Cell title="Tabs and segmented">
        <div className="kit-col">
          <Tabs
            label="People"
            defaultValue="users"
            tabs={[
              { value: 'users', label: 'Users', count: 6 },
              { value: 'invites', label: 'Invites' },
              { value: 'roles', label: 'Roles' },
            ]}
          />
          <div className="kit-framed">
            <Tabs
              label="Entry panel"
              variant="panel"
              defaultValue="seo"
              tabs={[
                { value: 'seo', label: 'SEO' },
                { value: 'history', label: 'History' },
                { value: 'comments', label: 'Comments 3' },
                { value: 'language', label: 'Language' },
              ]}
            />
          </div>
          <Segmented
            label="Range"
            defaultValue="30"
            options={[
              { value: '30', label: 'Last 30 days' },
              { value: '90', label: '90 days' },
              { value: 'all', label: 'All' },
            ]}
          />
          <p className="ui-help">
            Underline tabs for page sections, panel tabs in the docked side panel, segmented for a filter with 2–4
            choices.
          </p>
        </div>
      </Cell>

      <Cell title="Menu item pattern (kit.mitem): every menu row in the admin" wide>
        <div className="kit-row kit-gap-20 kit-top">
          <MenuSpecimen title="Plain">
            <Row>
              <MenuRowContent>Open</MenuRowContent>
            </Row>
            <Row>
              <MenuRowContent>Rename</MenuRowContent>
            </Row>
            <Row hi>
              <MenuRowContent>Copy link</MenuRowContent>
            </Row>
          </MenuSpecimen>
          <MenuSpecimen title="With icon">
            <Row>
              <MenuRowContent lead={<Pencil size={15} className="ui-icon" />}>Edit</MenuRowContent>
            </Row>
            <Row hi>
              <MenuRowContent lead={<Eye size={15} className="ui-icon" />}>Preview</MenuRowContent>
            </Row>
            <Row>
              <MenuRowContent lead={<Copy size={15} className="ui-icon" />}>Duplicate</MenuRowContent>
            </Row>
          </MenuSpecimen>
          <MenuSpecimen title="Checkbox, with count">
            <div className="ui-mh">Author</div>
            <Row>
              <StaticCheck on />
              <MenuRowContent meta={18}>Dana Levi</MenuRowContent>
            </Row>
            <Row hi>
              <StaticCheck />
              <MenuRowContent meta={12}>Omer Katz</MenuRowContent>
            </Row>
            <Row>
              <StaticCheck />
              <MenuRowContent meta={9}>Noa Ben Ami</MenuRowContent>
            </Row>
          </MenuSpecimen>
          <MenuSpecimen title="Radio">
            <div className="ui-mh">Show</div>
            <Row hi>
              <StaticRadio on />
              <MenuRowContent>All entries</MenuRowContent>
            </Row>
            <Row>
              <StaticRadio />
              <MenuRowContent>Only mine</MenuRowContent>
            </Row>
            <Row>
              <StaticRadio />
              <MenuRowContent>Agent drafts</MenuRowContent>
            </Row>
          </MenuSpecimen>
          <MenuSpecimen title="Tick (single choice)">
            <Row hi>
              <MenuRowContent meta="Default" tick={tick}>
                English
              </MenuRowContent>
            </Row>
            <Row>
              <MenuRowContent>Hebrew</MenuRowContent>
            </Row>
            <Row>
              <MenuRowContent>French</MenuRowContent>
            </Row>
          </MenuSpecimen>
          <MenuSpecimen title="Meta, shortcut, sub line">
            <Row>
              <MenuRowContent lead={<Inbox size={15} className="ui-icon" />} meta={3}>
                Assigned to me
              </MenuRowContent>
            </Row>
            <Row hi>
              <MenuRowContent lead={<Search size={15} className="ui-icon" />} shortcut="⌘K">
                Command menu
              </MenuRowContent>
            </Row>
            <Row>
              <MenuRowContent lead={<Send size={15} className="ui-icon" />} sub="Yael Cohen gets a notice">
                Send for review
              </MenuRowContent>
            </Row>
          </MenuSpecimen>
          <MenuSpecimen title="Danger, last, behind a confirm">
            <Row>
              <MenuRowContent lead={<EyeOff size={15} className="ui-icon" />}>Unpublish…</MenuRowContent>
            </Row>
            <hr className="ui-msep" />
            <Row danger>
              <MenuRowContent lead={<Trash2 size={15} className="ui-icon" />}>Delete…</MenuRowContent>
            </Row>
          </MenuSpecimen>
        </div>
        <p className="ui-help kit-mt-8 kit-mw-900">
          One row, always: indicator (icon, checkbox, radio or nothing), label, then meta, shortcut or tick at the right
          edge. 32 px tall, 6 px radius, highlighted row on muted. Headings and separators group rows. Built with
          kit.mitem; never a real checkbox or button inside a row.
        </p>
      </Cell>

      <Cell title="Stages, badges, chips, filter pills, keys">
        <div className="kit-col kit-gap-10">
          <div className="kit-row">
            <StageBadge stage="idea" />
            <StageBadge stage="draft" />
            <StageBadge stage="review" />
            <StageBadge stage="published" />
          </div>
          <div className="kit-row">
            <Badge>Default</Badge>
            <Badge tone="ok" icon={<CircleCheck size={12} className="ui-icon" aria-hidden />}>
              Up to date
            </Badge>
            <Badge tone="warn" icon={<TriangleAlert size={12} className="ui-icon" aria-hidden />}>
              Source changed
            </Badge>
            <Badge tone="err" icon={<CircleAlert size={12} className="ui-icon" aria-hidden />}>
              Broken link
            </Badge>
            <Badge tone="info">Scheduled</Badge>
            <Badge tone="vio">Doesn't count</Badge>
          </div>
          <div className="kit-row">
            <Chip onRemove={() => showToast('Removed “Seasonal”.')}>Seasonal</Chip>
            <FilterPill label="Author" />
            <FilterPill label="Stage" value="Draft" />
            <Kbd>⌘</Kbd>
            <Kbd>K</Kbd>
          </div>
        </div>
      </Cell>

      <Cell title="Avatars: people and agents">
        <div className="kit-col kit-gap-12">
          <div className="kit-row kit-gap-10">
            <Avatar name="Dana Levi" />
            <Avatar name="Omer Katz" size="lg" />
            <Avatar name="Noa Ben Ami" size="xl" />
            <AgentAvatar name="Claude" />
            <AgentAvatar name="Claude" size="lg" />
            <AgentAvatar name="Claude" size="xl" />
          </div>
          <div className="kit-row">
            <AgentName name="Claude" />
            <Badge tone="vio">Drafted by agent</Badge>
          </div>
          <p className="ui-help">
            People are round with initials. Agents are rounded squares with a spark, always named with “· agent”, so an
            agent is never mistaken for a person.
          </p>
        </div>
      </Cell>

      <Cell title="Toasts">
        <div className="kit-col kit-gap-8">
          <div className="ui-toast">
            <CircleCheck size={16} className="ui-icon" aria-hidden />
            <p className="ui-toast-text">Saved to draft</p>
          </div>
          <div className="ui-toast">
            <CircleAlert size={16} className="ui-icon" aria-hidden />
            <p className="ui-toast-text">Couldn't save. You are offline.</p>
            <span className="ui-toast-act kit-toast-act">Try again</span>
          </div>
        </div>
      </Cell>

      <Cell title="Dialog sizes (Base UI Dialog), radius 14, footer on a tinted strip" wide>
        <div className="kit-row kit-gap-20 kit-top kit-nowrap">
          {(
            [
              ['sm', 'Small', '400 px · confirm'],
              ['md', 'Medium', '520 px · forms'],
              ['lg', 'Large', '720 px · pickers, compare'],
            ] as const
          ).map(([size, title, text]) => (
            <div key={size} className={`ui-dlg kit-dlg kit-dlg-${size}`}>
              <div className="ui-dlg-h">
                <h3 className="ui-dlg-title kit-dlg-title">{title}</h3>
                <p className="ui-dlg-desc">{text}</p>
              </div>
              <div className="ui-dlg-b" />
              <div className="ui-dlg-f">
                <Button size="sm">Cancel</Button>
                <Button size="sm" variant="primary">
                  Save
                </Button>
              </div>
            </div>
          ))}
        </div>
      </Cell>
    </div>
  );
}

/* Live overlays: the real popups, opened by hand on the full kit page. */

const dialogSizes: DialogSize[] = ['sm', 'md', 'lg'];

function LiveOverlays() {
  return (
    <section className="kit-live" aria-label="Live overlays">
      <Popover label="Schedule" trigger={<Button size="sm">Popover</Button>}>
        <span className="ui-label">Schedule</span>
        <p className="ui-help">Times are in the site time zone. Yours is the same.</p>
      </Popover>
      {dialogSizes.map((size) => (
        <Dialog
          key={size}
          size={size}
          trigger={<Button size="sm">Dialog {size}</Button>}
          title={{ sm: 'Delete this entry?', md: 'Rename entry', lg: 'Compare versions' }[size]}
          description={{ sm: '400 px · confirm', md: '520 px · forms', lg: '720 px · pickers, compare' }[size]}
          footer={
            <>
              <DialogClose>
                <Button size="sm">Cancel</Button>
              </DialogClose>
              <DialogClose>
                <Button size="sm" variant={size === 'sm' ? 'danger' : 'primary'}>
                  {size === 'sm' ? 'Delete' : 'Save'}
                </Button>
              </DialogClose>
            </>
          }
        >
          {size === 'md' && (
            <Field label="Title">
              <Input defaultValue="Winter menu is here" />
            </Field>
          )}
        </Dialog>
      ))}
      <Button size="sm" onClick={() => showToast('Saved to draft')}>
        Show a toast
      </Button>
      <Button
        size="sm"
        onClick={() => showToast("Couldn't save. You are offline.", { label: 'Try again', onClick: () => undefined })}
      >
        Toast with action
      </Button>
    </section>
  );
}
