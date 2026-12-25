import { zodResolver } from '@hookform/resolvers/zod';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Link, useBlocker, useNavigate } from '@tanstack/react-router';
import { useEffect, useState } from 'react';
import { FormProvider, useForm } from 'react-hook-form';
import { z } from 'zod';
import { ApiError, sessionQuery } from '../api';
import type { ContentField, ContentType } from '../content-model';
import { createEntry, type EntryInput, entryKeys } from '../entries';
import { untitledSlug } from '../entry-list';
import { typistOf } from '../entry-save';
import { applyServerErrors } from '../form-errors';
import { invalidateEntryWrites, siteQuery } from '../nav';
import { slugify } from '../slug';
import { Button } from '../ui/Button';
import { Field, FormAlert, Input } from '../ui/Field';
import { Dialog } from '../ui/Overlay';
import { Card, Page, PageHeader } from '../ui/Page';
import { samePage, useCreatedEntry } from './created-entry';
import { CustomFields, RequiredMark } from './CustomFields';
import { defaultFieldValues, fieldsSchema, missingFields, newFields } from './custom-fields';
import { entryText, EntryTextContext } from './entry-text';
import { EntryFormSchema } from './form';

const newEntrySchema = (fields: readonly ContentField[]) =>
  z
    .object({ title: EntryFormSchema.shape.title, fields: fieldsSchema(fields) })
    // The API names one missing field per answer; a new entry often lacks several.
    .superRefine((values, ctx) => {
      for (const f of missingFields(fields, values.fields)) {
        ctx.addIssue({ code: 'custom', path: ['fields', f.key], message: `${f.label} is required` });
      }
    });

type NewEntryValues = z.infer<ReturnType<typeof newEntrySchema>>;

// Two entries of a type and language cannot share a slug, but they may share a
// title, as a monthly meetup does. The second one gets a random ending.
async function createWithFreeSlug(input: EntryInput, typist: string | undefined) {
  try {
    return await createEntry(input, typist);
  } catch (err) {
    if (!(err instanceof ApiError && err.status === 409) || err.problem.code === 'user_changed') throw err;
    return createEntry({ ...input, slug: `${input.slug.slice(0, 180)}-${untitledSlug().slice('untitled-'.length)}` }, typist);
  }
}

// The first save of an entry whose type has required fields: the API stores
// none without them. The editor takes over from there.
export function NewEntryForm({ type, fields, lang }: { type: ContentType; fields: ContentField[]; lang: string | undefined }) {
  const [{ type: openedType, fields: openedFields }] = useState(() => ({ type, fields }));
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const { here, sameUser, stillAt, offer } = useCreatedEntry();
  const { data: session } = useQuery(sessionQuery);
  const { data: site } = useQuery(siteQuery);
  const text = lang ? entryText(lang, site) : {};
  const [typist] = useState(() => session && typistOf(session));
  const form = useForm<NewEntryValues>({
    resolver: zodResolver(newEntrySchema(openedFields)),
    defaultValues: { title: '', fields: defaultFieldValues(openedFields) },
  });
  const {
    register,
    handleSubmit,
    setError,
    formState: { errors, isDirty },
  } = form;
  const create = useMutation({
    mutationFn: ({ values, language }: { values: NewEntryValues; language: string }) =>
      createWithFreeSlug({
        type: openedType.key,
        lang: language,
        slug: slugify(values.title) || untitledSlug(),
        title: values.title,
        body: [],
        seo: {},
        fields: newFields(openedFields, values.fields),
      }, typist),
    meta: { errorToast: false },
    onMutate: here,
    onSuccess: (entry, _sent, from) => {
      if (!sameUser(from)) return;
      queryClient.setQueryData(entryKeys.detail(entry.id), entry);
      invalidateEntryWrites(queryClient);
      if (stillAt(from)) void navigate({ to: '/entries/$id', params: { id: entry.id }, replace: true, ignoreBlocker: true });
      else offer(entry);
    },
  });
  const { error: refused } = create;
  // An effect, not onError: the fields are still disabled in onError, and a
  // disabled field cannot take focus.
  useEffect(() => {
    if (refused) applyServerErrors(refused, setError, ['title', ...openedFields.map((f) => `fields.${f.key}` as const)]);
  }, [refused, setError, openedFields]);
  const blocker = useBlocker({
    shouldBlockFn: ({ current, next }) => isDirty && !samePage(current, next),
    enableBeforeUnload: () => isDirty,
    withResolver: true,
  });
  return (
    <Page className="ed-new">
      <PageHeader title={`New ${openedType.singular}`} sub={<Link to="/entries" search={{ type: openedType.key }}>All {openedType.plural}</Link>} />
      <EntryTextContext.Provider value={text}>
        <FormProvider {...form}>
          <form noValidate onSubmit={handleSubmit((values) => lang && create.mutate({ values, language: lang }))}>
            <Card
              footer={
                <Button type="submit" variant="primary" disabled={!lang || create.isPending} aria-busy={create.isPending}>
                  {create.isPending ? 'Creating…' : `Create ${openedType.singular}`}
                </Button>
              }
            >
              <FormAlert errors={errors} />
              <Field
                label={
                  <>
                    Title
                    <RequiredMark />
                  </>
                }
                error={errors.title?.message}
              >
                <Input {...text} {...register('title')} aria-required disabled={create.isPending} />
              </Field>
              <CustomFields fields={openedFields} readOnly={create.isPending} />
            </Card>
          </form>
        </FormProvider>
      </EntryTextContext.Provider>
      <Dialog
        open={blocker.status === 'blocked'}
        onOpenChange={(open) => {
          if (!open) blocker.reset?.();
        }}
        size="sm"
        role="alertdialog"
        title="Leave without saving?"
        footer={
          <>
            <Button variant="primary" onClick={() => blocker.reset?.()}>
              Stay
            </Button>
            <Button onClick={() => blocker.proceed?.()}>Leave</Button>
          </>
        }
      >
        <p>This {openedType.singular} is not created yet.</p>
      </Dialog>
    </Page>
  );
}
