import { useQuery, useSuspenseQuery } from '@tanstack/react-query';
import { useState } from 'react';
import { sessionQuery } from '../api';
import { type ContentField, contentModelQuery, contentType, visibleFields } from '../content-model';
import type { Entry, EntryInput } from '../entries';
import { changedFields, fieldsSchema, fieldValues, missingFields } from './custom-fields';
import * as base from './form';

// The entry form with the custom fields of the entry's type added: their
// values, their validation, their share of a save and their place in the list
// of fields a server error may land on.
export function entryForm(fields: readonly ContentField[]) {
  const paths = fields.map((f) => `fields.${f.key}` as const);
  return {
    customFields: fields,
    EntryFormSchema: base.EntryFormSchema.extend({ fields: fieldsSchema(fields) }),
    entryFields: base.entryFields.flatMap((name) => (name === 'slug' ? [name, ...paths] : [name])),
    formValues: (entry: Entry): base.EntryFormValues => ({ ...base.formValues(entry), fields: fieldValues(fields, entry.fields) }),
    toInput: (entry: Entry, values: base.EntryFormValues): EntryInput => {
      const changed = changedFields(fields, values.fields, entry.fields);
      return { ...base.toInput(entry, values), ...(Object.keys(changed).length > 0 && { fields: changed }) };
    },
    // The API refuses every save while a required field is empty, so autosave
    // waits for it. A save the editor asks for goes out and shows the refusal.
    mayAutosave: (values: base.EntryFormValues) => missingFields(fields, values.fields).length === 0,
  };
}

// An open editor keeps the model it opened with. When the server's changes
// meanwhile, the API's answer to the next save lands on the field it names.
export function useEntryForm(entry: Pick<Entry, 'type'>) {
  const { data: model } = useSuspenseQuery(contentModelQuery);
  const { data: session } = useQuery(sessionQuery);
  const [form] = useState(() => {
    const type = contentType(model, entry.type);
    return { ...entryForm(visibleFields(type, session)), noun: { one: type?.singular ?? 'entry', many: type?.plural ?? 'entries' }, contentType: type };
  });
  return form;
}
