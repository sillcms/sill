import {
  ArrowDownUp,
  ArrowUpDown,
  CircleAlert,
  CircleCheck,
  Copy,
  Ellipsis,
  Eye,
  FolderInput,
  ListFilter,
  Pencil,
  Send,
  Trash2,
  TriangleAlert,
  UserRound,
  Command,
  CopyPlus,
  X,
} from 'lucide-react';
import { type ReactNode, useEffect, useState } from 'react';
import { showToast } from '../../toast';
import { Avatar, AgentAvatar, AgentName } from '../Avatar';
import { Badge, Chip, Kbd, type Stage, StageBadge } from '../Badge';
import { Button, IconButton } from '../Button';
import { Checkbox, Radio, RadioCard, RadioGroup, Segmented, Switch } from '../Choice';
import { Combobox, type ComboItem } from '../Combobox';
import { Field, Input, Textarea } from '../Field';
import { Menu, MenuCheckboxItem, MenuGroup, MenuItem, MenuRadioGroup, MenuRadioItem, MenuSeparator } from '../Menu';
import { Dialog, DialogClose, type DialogSize, Popover, Tooltip } from '../Overlay';
import { NumberField, Slider } from '../Range';
import { Select } from '../Select';
import { Pagination, SortHeader, Table } from '../Table';
import { TabPanel, Tabs } from '../Tabs';
import './kit.css';

type Theme = 'system' | 'light' | 'dark';

function useDocumentTheme(theme: Theme) {
  useEffect(() => {
    const root = document.documentElement;
    if (theme === 'system') delete root.dataset.theme;
    else root.dataset.theme = theme;
    return () => {
      delete root.dataset.theme;
    };
  }, [theme]);
}

function Section({ title, wide = false, children }: { title: string; wide?: boolean; children: ReactNode }) {
  return (
    <section className={wide ? 'kit-sec kit-wide' : 'kit-sec'}>
      <h2 className="kit-cap">{title}</h2>
      {children}
    </section>
  );
}

const stageFilter: Array<{ stage: Stage; count: number }> = [
  { stage: 'idea', count: 6 },
  { stage: 'draft', count: 14 },
  { stage: 'review', count: 3 },
  { stage: 'published', count: 25 },
];

const authorFilter = [
  { id: 'dana', name: 'Dana Levi', count: 18 },
  { id: 'omer', name: 'Omer Katz', count: 12 },
  { id: 'noa', name: 'Noa Ben Ami', count: 9 },
];

const dialogSizes: DialogSize[] = ['sm', 'md', 'lg'];

const roles = [
  { value: 'admin', label: 'Admin', meta: 'Everything' },
  { value: 'editor', label: 'Editor', meta: 'Publishes' },
  { value: 'writer', label: 'Writer', meta: 'Drafts' },
  { value: 'reviewer', label: 'Reviewer', meta: 'Approves' },
];

export default function KitPage() {
  const [theme, setTheme] = useState<Theme>('system');
  useDocumentTheme(theme);

  const [tags, setTags] = useState<ComboItem[]>([
    { value: 'menu', label: 'Menu', meta: '8 posts' },
    { value: 'seasonal', label: 'Seasonal', meta: '14 posts' },
    { value: 'seafood', label: 'Seafood', meta: '3 posts' },
  ]);
  const [chosen, setChosen] = useState(['menu']);
  const [stages, setStages] = useState(['draft', 'review']);
  const [authors, setAuthors] = useState(['dana']);
  const [sort, setSort] = useState('updated');
  const [order, setOrder] = useState('newest');
  const [show, setShow] = useState('all');
  const [lang, setLang] = useState('en');
  const [page, setPage] = useState(2);
  const [smallPage, setSmallPage] = useState(1);
  const [selected, setSelected] = useState(['suppliers']);
  const [nameSort, setNameSort] = useState<'ascending' | 'descending'>('ascending');
  const [about, setAbout] = useState('Slow braises, root vegetables and bread baked twice a day.');

  const rows: Array<{ id: string; name: string; stage: Stage; updated: string }> = [
    { id: 'spring', name: 'Spring opening hours', stage: 'published', updated: '2 min ago' },
    { id: 'suppliers', name: 'How we choose our suppliers', stage: 'review', updated: '1 h ago' },
    { id: 'winter', name: 'Winter menu is here', stage: 'draft', updated: '3 h ago' },
  ];
  const toggleRow = (id: string) =>
    setSelected((now) => (now.includes(id) ? now.filter((x) => x !== id) : [...now, id]));
  const toggle = (list: string[], id: string, on: boolean) => (on ? [...list, id] : list.filter((x) => x !== id));

  return (
    <div className="kit">
      <header className="kit-head">
        <div>
          <h1 className="kit-title">Admin kit</h1>
          <p className="ui-help">Development only. Every styled component, on the design tokens.</p>
        </div>
        <Segmented
          label="Theme"
          value={theme}
          onValueChange={(next) => {
            if (next === 'system' || next === 'light' || next === 'dark') setTheme(next);
          }}
          options={[
            { value: 'system', label: 'System' },
            { value: 'light', label: 'Light' },
            { value: 'dark', label: 'Dark' },
          ]}
        />
      </header>

      <div className="kit-grid">
        <Section title="Buttons">
          <div className="kit-row">
            <Button variant="primary">Primary</Button>
            <Button>Secondary</Button>
            <Button variant="ghost">Ghost</Button>
            <Button variant="danger">Delete</Button>
          </div>
          <div className="kit-row">
            <Button variant="primary" size="sm">
              Small
            </Button>
            <Button size="lg">Large</Button>
            <Button disabled>Disabled</Button>
            <Button variant="primary">
              <Send size={16} className="ui-icon" aria-hidden />
              Send for review
            </Button>
          </div>
          <div className="kit-row">
            <Tooltip content="Copy link">
              <IconButton label="Copy link" bordered>
                <Copy size={16} className="ui-icon" aria-hidden />
              </IconButton>
            </Tooltip>
            <Tooltip content="Preview">
              <IconButton label="Preview">
                <Eye size={16} className="ui-icon" aria-hidden />
              </IconButton>
            </Tooltip>
            <span className="ui-help">Tooltips: 500 ms on hover, at once on focus.</span>
          </div>
        </Section>

        <Section title="Text input and textarea">
          <div className="kit-col">
            <Field label="Default" description="Helper text says what the field controls.">
              <Input placeholder="Café Lune" />
            </Field>
            <Field label="With an error" error="Slugs use lowercase letters, numbers and dashes.">
              <Input defaultValue="winter menu" className="kit-mono" />
            </Field>
            <Field label="Disabled" disabled>
              <Input defaultValue="cafelune.example" />
            </Field>
            <Field label="Textarea" count={{ length: about.length, max: 160 }}>
              <Textarea value={about} onChange={(e) => setAbout(e.target.value)} />
            </Field>
          </div>
        </Section>

        <Section title="Select and combobox">
          <div className="kit-col">
            <Select label="Role" options={roles} defaultValue="editor" />
            <Combobox
              label="Tags"
              items={tags}
              value={chosen}
              onValueChange={setChosen}
              createNoun="tag"
              onCreate={(text) => {
                const value = text.toLocaleLowerCase().replace(/\s+/g, '-');
                setTags((now) => [...now, { value, label: text, meta: 'new' }]);
                setChosen((now) => [...now, value]);
              }}
              placeholder="Add a tag"
            />
          </div>
        </Section>

        <Section title="Checkbox, switch, radio">
          <div className="kit-col kit-tight">
            <span className="ui-label">Checkbox</span>
            <Checkbox defaultChecked>Show in menu</Checkbox>
            <Checkbox>Pin to top</Checkbox>
            <Checkbox indeterminate>Some selected</Checkbox>
            <Checkbox disabled>Disabled</Checkbox>
            <span className="ui-label">Switch</span>
            <Switch defaultChecked>Allow comments</Switch>
            <Switch>Hide from search</Switch>
            <Switch defaultChecked disabled>
              Disabled
            </Switch>
            <span className="ui-label">Radio</span>
            <RadioGroup label="Access" defaultValue="read">
              <Radio value="read">Read</Radio>
              <Radio value="write">Read and write</Radio>
            </RadioGroup>
          </div>
        </Section>

        <Section title="Number field and slider">
          <div className="kit-col">
            <NumberField
              label="Posts per page"
              defaultValue={6}
              min={1}
              max={24}
              description="Posts per page on the blog, 1 to 24."
            />
            <Slider
              label="Image quality"
              defaultValue={80}
              min={40}
              max={100}
              format={{ style: 'unit', unit: 'percent' }}
              description="Image quality for uploads. Lower is smaller and faster."
            />
          </div>
        </Section>

        <Section title="Radio cards">
          <RadioGroup label="Who can see it" defaultValue="public">
            <RadioCard value="public" title="Public" description="Anyone on cafelune.example can read it." />
            <RadioCard value="link" title="Link only" description="Hidden from menus and search; the link works." />
            <RadioCard value="admins" title="Admins only" description="Only signed-in people see it." />
          </RadioGroup>
        </Section>

        <Section title="Menus (kit.mitem rows)" wide>
          <div className="kit-row">
            <Menu
              label="Post actions"
              trigger={
                <IconButton label="Actions for Winter menu is here" bordered>
                  <Ellipsis size={16} className="ui-icon" aria-hidden />
                </IconButton>
              }
            >
              <MenuItem icon={<Pencil size={16} className="ui-icon" />} shortcut="E">
                Edit
              </MenuItem>
              <MenuItem icon={<Eye size={16} className="ui-icon" />} shortcut="P">
                Preview
              </MenuItem>
              <MenuItem icon={<CopyPlus size={16} className="ui-icon" />} shortcut="⌘D">
                Duplicate
              </MenuItem>
              <MenuItem icon={<FolderInput size={16} className="ui-icon" />}>Move to…</MenuItem>
              <MenuSeparator />
              <MenuItem icon={<Trash2 size={16} className="ui-icon" />} danger>
                Delete…
              </MenuItem>
            </Menu>

            <Menu
              label="Stage"
              trigger={
                <Button size="sm">
                  <ListFilter size={16} className="ui-icon" aria-hidden />
                  Stage: {stages.length} selected
                </Button>
              }
            >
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
              <MenuItem icon={<X size={16} className="ui-icon" />} onClick={() => setStages([])}>
                Clear filter
              </MenuItem>
            </Menu>

            <Menu
              label="Sort"
              trigger={
                <Button size="sm">
                  <ArrowDownUp size={16} className="ui-icon" aria-hidden />
                  Sort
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

            <Menu label="Author" trigger={<Button size="sm">Author</Button>}>
              <MenuGroup label="Author">
                {authorFilter.map(({ id, name, count }) => (
                  <MenuCheckboxItem
                    key={id}
                    checked={authors.includes(id)}
                    onCheckedChange={(on) => setAuthors((now) => toggle(now, id, on))}
                    meta={count}
                  >
                    {name}
                  </MenuCheckboxItem>
                ))}
              </MenuGroup>
            </Menu>

            <Menu label="Show" trigger={<Button size="sm">Show</Button>}>
              <MenuRadioGroup label="Show" value={show} onValueChange={setShow}>
                <MenuRadioItem value="all">All entries</MenuRadioItem>
                <MenuRadioItem value="mine">Only mine</MenuRadioItem>
                <MenuRadioItem value="agent">Agent drafts</MenuRadioItem>
              </MenuRadioGroup>
            </Menu>

            <Menu label="Language" trigger={<Button size="sm">Language</Button>}>
              <MenuRadioGroup value={lang} onValueChange={setLang}>
                <MenuRadioItem value="en" indicator="tick" meta="Default">
                  English
                </MenuRadioItem>
                <MenuRadioItem value="he" indicator="tick">
                  Hebrew
                </MenuRadioItem>
                <MenuRadioItem value="fr" indicator="tick">
                  French
                </MenuRadioItem>
              </MenuRadioGroup>
            </Menu>

            <Menu label="More" trigger={<Button size="sm">Meta and sub line</Button>}>
              <MenuItem icon={<UserRound size={16} className="ui-icon" />} meta={3}>
                Assigned to me
              </MenuItem>
              <MenuItem icon={<Command size={16} className="ui-icon" />} shortcut="⌘K">
                Command menu
              </MenuItem>
              <MenuItem icon={<Send size={16} className="ui-icon" />} sub="Yael Cohen gets a notice">
                Send for review
              </MenuItem>
            </Menu>
          </div>
          <p className="ui-help">
            One row, always: indicator (icon, checkbox, radio or nothing), label, then meta, shortcut or tick. 32 px
            tall, 6 px radius, highlighted row on muted.
          </p>
        </Section>

        <Section title="Popover and dialogs">
          <div className="kit-row">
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
          </div>
        </Section>

        <Section title="Tabs and segmented">
          <div className="kit-col">
            <Tabs
              label="People"
              defaultValue="users"
              tabs={[
                { value: 'users', label: 'Users', count: 6 },
                { value: 'invites', label: 'Invites' },
                { value: 'roles', label: 'Roles' },
              ]}
            >
              <TabPanel value="users">
                <p className="ui-help">Users panel.</p>
              </TabPanel>
              <TabPanel value="invites">
                <p className="ui-help">Invites panel.</p>
              </TabPanel>
              <TabPanel value="roles">
                <p className="ui-help">Roles panel.</p>
              </TabPanel>
            </Tabs>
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
            <Segmented
              label="Range"
              defaultValue="30"
              options={[
                { value: '30', label: 'Last 30 days' },
                { value: '90', label: '90 days' },
                { value: 'all', label: 'All' },
              ]}
            />
          </div>
        </Section>

        <Section title="Stages, badges, chips, keys">
          <div className="kit-col kit-tight">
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
              <Kbd>⌘</Kbd>
              <Kbd>K</Kbd>
            </div>
          </div>
        </Section>

        <Section title="Avatars: people and agents">
          <div className="kit-col kit-tight">
            <div className="kit-row">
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
          </div>
        </Section>

        <Section title="Toasts">
          <div className="kit-row">
            <Button size="sm" onClick={() => showToast('Saved to draft')}>
              Show a toast
            </Button>
            <Button
              size="sm"
              onClick={() =>
                showToast("Couldn't save. You are offline.", { label: 'Try again', onClick: () => undefined })
              }
            >
              Toast with action
            </Button>
          </div>
        </Section>

        <Section title="Table and pagination" wide>
          <Table label="Entries">
            <thead>
              <tr>
                <th className="kit-ck">
                  <span className="ui-sr">Select</span>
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
                  <td className="kit-strong">{row.name}</td>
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
          <Pagination page={page} perPage={50} total={284} onPageChange={setPage} />
          <Pagination page={smallPage} perPage={8} total={48} onPageChange={setSmallPage} compact />
          <p className="ui-help">
            <ArrowUpDown size={12} className="ui-icon" aria-hidden /> Lists show 50 by default, 100 at most.
          </p>
        </Section>

        <Section title="Type">
          <div className="kit-col kit-tight">
            <span className="kit-page-title">Page title · Geist 22 semibold</span>
            <span>Interface text · Geist 14 regular</span>
            <span className="kit-xs">12 px is the floor</span>
            <span className="kit-serif">Your words, in serif: Source Serif 4</span>
            <span className="kit-serif">
              <em>Italic for emphasis in the editor</em>
            </span>
            <span className="kit-mono">/posts/winter-menu</span>
          </div>
        </Section>
      </div>
    </div>
  );
}
