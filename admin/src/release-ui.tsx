import { zodResolver } from '@hookform/resolvers/zod';
import { useInfiniteQuery, useQuery, useSuspenseQuery } from '@tanstack/react-query';
import { useId, useMemo } from 'react';
import { useForm } from 'react-hook-form';
import { z } from 'zod';
import { sessionQuery } from './api';
import { scheduleTimeZone } from './calendar';
import { applyServerErrors } from './form-errors';
import { siteQuery } from './nav';
import { can } from './capabilities';
import { PreviewLinkList } from './preview-link-list';
import { mayManage, type Release, releasePreviewLinksQuery, type ReleaseStatus, revokeReleasePreviewLink, STATUS_WORDS } from './releases';
import { Badge, type BadgeTone } from './ui/Badge';
import { Button } from './ui/Button';
import { Field, FormAlert, Input } from './ui/Field';
import { Dialog, DialogClose } from './ui/Overlay';
import './releases.css';

const TONES: Record<ReleaseStatus, BadgeTone> = {
  open: 'default',
  scheduled: 'info',
  publishing: 'vio',
  published: 'ok',
  failed: 'err',
};

export const NameSchema = z.object({
  // The API counts characters as code points, so an emoji counts once.
  name: z
    .string()
    .trim()
    .min(1, 'Give the release a name.')
    .refine((name) => [...name].length <= 200, 'Use at most 200 characters.'),
});
type NameValues = z.infer<typeof NameSchema>;

// Naming a new release, or renaming one. onSave rejects with the API's error,
// which lands on the field.
export function ReleaseNameDialog({
  title,
  description,
  submitLabel,
  defaultName = '',
  onSave,
  onClose,
}: {
  title: string;
  description?: string;
  submitLabel: string;
  defaultName?: string;
  onSave: (name: string) => Promise<unknown>;
  onClose: () => void;
}) {
  const formId = useId();
  const {
    register,
    handleSubmit,
    setError,
    formState: { errors, isSubmitting },
  } = useForm<NameValues>({ resolver: zodResolver(NameSchema), defaultValues: { name: defaultName } });
  const submit = handleSubmit(async ({ name }) => {
    try {
      await onSave(name);
    } catch (err) {
      applyServerErrors(err, setError, ['name']);
    }
  });
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !isSubmitting) onClose();
      }}
      size="sm"
      title={title}
      {...(description && { description })}
      footer={
        <>
          <DialogClose>
            <Button disabled={isSubmitting}>Cancel</Button>
          </DialogClose>
          <Button type="submit" form={formId} variant="primary" disabled={isSubmitting} aria-busy={isSubmitting}>
            {submitLabel}
          </Button>
        </>
      }
    >
      <form id={formId} onSubmit={(e) => void submit(e)} noValidate>
        <FormAlert errors={errors} />
        <Field label="Name" error={errors.name?.message}>
          <Input type="text" autoComplete="off" {...register('name')} />
        </Field>
      </form>
    </Dialog>
  );
}

export function StatusBadge({ status }: { status: ReleaseStatus }) {
  return <Badge tone={TONES[status]}>{STATUS_WORDS[status]}</Badge>;
}

// Mirrors the API: the owner, or a user who may edit any entry, gets every
// link; anyone else the links they made.
export function ReleasePreviewLinksDialog({ release, onClose }: { release: Release; onClose: () => void }) {
  const { data: me } = useSuspenseQuery(sessionQuery);
  const pages = useInfiniteQuery(releasePreviewLinksQuery(release.id));
  // A link can repeat on a later page: it keeps its place and shows the later,
  // fresher state.
  const unique = useMemo(
    () => pages.data && [...new Map(pages.data.pages.flat().map((link) => [link.id, link])).values()],
    [pages.data],
  );
  const links = {
    data: unique,
    isError: pages.isError,
    refetch: async () => {
      await pages.refetch();
    },
  };
  return (
    <Dialog
      open
      onOpenChange={(open) => !open && onClose()}
      title="Preview links"
      description={`Anyone with a link that is on can see the entries in ${release.name}, without signing in.${mayManage(me, release) ? '' : ' Only links you made are listed.'}`}
      footer={<DialogClose><Button>Done</Button></DialogClose>}
    >
      <PreviewLinkList
        links={links}
        {...(can(me, 'entries:edit_own') && { revoke: (link) => revokeReleasePreviewLink(release.id, link.id) })}
        empty="No preview links."
        suspended="the person who made it can no longer share any entry in this release"
        revokeEffect="Anyone using it sees an error instead of the release."
      />
      {pages.hasNextPage && (
        <Button size="sm" disabled={pages.isFetchingNextPage} onClick={() => void pages.fetchNextPage()}>
          Show more
        </Button>
      )}
    </Dialog>
  );
}

// The zone releases are scheduled in, as for entries: the site's, the
// profile's, then the browser's.
export function useReleaseZone(): { zone: string; phrase: string } {
  const site = useQuery(siteQuery);
  const session = useQuery(sessionQuery);
  const zone = scheduleTimeZone(site.data?.timezone, session.data?.time_zone);
  const phrase = site.data?.timezone ? 'the site time zone' : session.data?.time_zone ? 'your time zone' : 'the browser time zone';
  return { zone, phrase };
}

// "Dec 14, 09:00" in the scheduling zone.
export function useReleaseTime(): (at: string) => string {
  const { zone } = useReleaseZone();
  return useMemo(() => {
    const format = new Intl.DateTimeFormat('en-US', {
      timeZone: zone,
      month: 'short',
      day: 'numeric',
      hour: '2-digit',
      minute: '2-digit',
      hourCycle: 'h23',
    });
    return (at: string) => format.format(new Date(at));
  }, [zone]);
}
