import { Avatar as BaseAvatar } from '@base-ui/react/avatar';
import { Sparkles } from 'lucide-react';
import { cx } from './cx';
import { avatarTone, initials } from './helpers';

export type AvatarSize = 'md' | 'lg' | 'xl';

const iconSize: Record<AvatarSize, number> = { md: 14, lg: 16, xl: 20 };

// Avatars sit beside the person's name, so by default they are hidden from screen
// readers; pass `labelled` when the avatar stands alone.
function a11y(name: string, labelled: boolean) {
  return labelled ? { role: 'img', 'aria-label': name } : { 'aria-hidden': true };
}

// People are round with initials.
export function Avatar({
  name,
  src,
  size = 'md',
  labelled = false,
}: {
  name: string;
  src?: string;
  size?: AvatarSize;
  labelled?: boolean;
}) {
  return (
    <BaseAvatar.Root
      className={cx('ui-av', `ui-av-${avatarTone(name)}`, size !== 'md' && `ui-av-${size}`)}
      {...a11y(name, labelled)}
    >
      {src && <BaseAvatar.Image src={src} alt="" />}
      <BaseAvatar.Fallback>{initials(name)}</BaseAvatar.Fallback>
    </BaseAvatar.Root>
  );
}

// Agents are rounded squares with a spark, so an agent is never mistaken for a person.
export function AgentAvatar({
  name,
  size = 'md',
  labelled = false,
}: {
  name: string;
  size?: AvatarSize;
  labelled?: boolean;
}) {
  return (
    <span
      className={cx('ui-av', 'ui-av-agent', size !== 'md' && `ui-av-${size}`)}
      {...a11y(`${name} · agent`, labelled)}
    >
      <Sparkles size={iconSize[size]} className="ui-icon" aria-hidden />
    </span>
  );
}

// An agent is always named with "· agent".
export function AgentName({ name }: { name: string }) {
  return (
    <span className="ui-agent-name">
      <AgentAvatar name={name} />
      <span>
        {name} <span className="ui-agent-tag">· agent</span>
      </span>
    </span>
  );
}
