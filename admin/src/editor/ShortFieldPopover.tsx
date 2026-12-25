import { zodResolver } from '@hookform/resolvers/zod';
import { useForm } from 'react-hook-form';
import { z } from 'zod';
import { apiTakes, LINK_RULE, linkHref } from '../pt/href';
import { Button } from '../ui/Button';
import { Field, Input } from '../ui/Field';
import { AnchoredPopover, PopoverClose, type PopoverAnchor } from '../ui/Overlay';
import type { ShortField, ShortFieldPatch } from './short-fields';
import { useEntryText } from './entry-text';

const filled = (message: string) => z.string().refine((v) => v.trim() !== '', message);
// The text of a button can change while its stored address waits to be corrected.
const buttonSchema = (stored: string) => z.object({
  text: filled('Button text is required.'),
  href: filled('Button link is required.')
    .refine((v) => v.trim() === '' || linkHref(v) !== null || (v === stored && apiTakes(v)), LINK_RULE)
    .transform((v) => linkHref(v) ?? v),
});
const ImageSchema = z.object({ alt: z.string() });

// One field clicked on the page, with where it sits in the admin's window.
// `opened` differs each time, so a field opened while the last one fades out
// starts from its own text.
export type ShortEdit = { opened: number; key: string; field: string; value: ShortField; anchor: PopoverAnchor };

// The popover beside a button or image on the live preview. Nothing changes
// until Save; on a phone it takes the place of the section sheet's fields.
export function ShortFieldPopover({
  edit,
  open,
  onSave,
  onClose,
  returnFocus,
}: {
  // The last field opened; it stays while the popover closes.
  edit: ShortEdit;
  open: boolean;
  // False when the section can no longer take the patch; the popover then stays.
  onSave: (patch: ShortFieldPatch) => boolean;
  onClose: () => void;
  // The page, which takes focus back when the popover closes.
  returnFocus: () => HTMLElement | null;
}) {
  const { value } = edit;
  return (
    <AnchoredPopover open={open} onClose={onClose} title={value.kind === 'button' ? 'Button' : 'Image'} anchor={edit.anchor} finalFocus={returnFocus} className="ed-short" positionerClassName="ed-short-at">
      {value.kind === 'button' ? <ButtonForm key={edit.opened} value={value} onSave={onSave} /> : <ImageForm key={edit.opened} value={value} onSave={onSave} />}
    </AnchoredPopover>
  );
}

const REFUSED = 'Not changed: this section can no longer be edited here. Copy any text you want to keep, then press Cancel.';

function Refused({ message }: { message: string | undefined }) {
  return message ? (
    <p role="alert" className="ed-error">
      {message}
    </p>
  ) : null;
}

function Actions() {
  return (
    <div className="ed-short-actions">
      <PopoverClose>
        <Button>Cancel</Button>
      </PopoverClose>
      <Button type="submit" variant="primary">
        Save
      </Button>
    </div>
  );
}

function ButtonForm({ value, onSave }: { value: Extract<ShortField, { kind: 'button' }>; onSave: (patch: ShortFieldPatch) => boolean }) {
  const {
    register,
    handleSubmit,
    setError,
    formState: { errors },
  } = useForm({ resolver: zodResolver(buttonSchema(value.href)), defaultValues: { text: value.text, href: value.href } });
  const text = useEntryText();
  return (
    <form
      className="ed-short-form"
      noValidate
      onSubmit={handleSubmit((patch) => {
        if (!onSave(patch)) setError('root', { message: REFUSED });
      })}
    >
      <Field label="Button text" error={errors.text?.message}>
        <Input {...text} {...register('text')} />
      </Field>
      <Field label="Button link" error={errors.href?.message}>
        <Input dir="ltr" {...register('href')} />
      </Field>
      <Refused message={errors.root?.message} />
      <Actions />
    </form>
  );
}

function ImageForm({ value, onSave }: { value: Extract<ShortField, { kind: 'image' }>; onSave: (patch: ShortFieldPatch) => boolean }) {
  const {
    register,
    handleSubmit,
    setError,
    formState: { errors },
  } = useForm({ resolver: zodResolver(ImageSchema), defaultValues: { alt: value.alt } });
  const text = useEntryText();
  return (
    <form
      className="ed-short-form"
      noValidate
      onSubmit={handleSubmit((patch) => {
        if (!onSave(patch)) setError('root', { message: REFUSED });
      })}
    >
      <img src={value.src} alt="" className="sec-thumb" />
      <Field label="Alternative text">
        <Input {...text} {...register('alt')} />
      </Field>
      <Refused message={errors.root?.message} />
      <Actions />
    </form>
  );
}
