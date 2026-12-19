import { zodResolver } from '@hookform/resolvers/zod';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { useBlocker } from '@tanstack/react-router';
import { ExternalLink, Save } from 'lucide-react';
import { useId, useState } from 'react';
import { Controller, useForm } from 'react-hook-form';
import {
  ADMIN_CRAWLERS,
  AgentPolicyFormSchema,
  type AgentPolicyFormValues,
  agentPolicyFormValues,
  agentPolicyInput,
  crawlerAllowed,
  effectiveSwitch,
  type PolicyDefault,
  policySwitches,
  purposeLabel,
} from './ai-crawlers';
import { reachabilityQuery } from './agents';
import { ApiError, errorText } from './api';
import { applyServerErrors } from './form-errors';
import { saveSettings, settingsQuery, type SiteSettings } from './settings';
import { showToast } from './toast';
import { Button } from './ui/Button';
import { Radio, RadioGroup, Switch } from './ui/Choice';
import { FormAlert } from './ui/Field';
import { Dialog } from './ui/Overlay';
import { Card } from './ui/Page';
import { Table } from './ui/Table';

function onOff(value: boolean): string {
  return value ? 'on' : 'off';
}

export function AgentPolicyForm({ settings }: { settings: SiteSettings }) {
  const queryClient = useQueryClient();
  const formId = useId();
  // The settings this form last read or saved. A save builds from these, so a reload after a 409 feeds the next save.
  const [base, setBase] = useState(settings);
  const [conflict, setConflict] = useState(false);
  const [reloading, setReloading] = useState(false);
  const defaults: PolicyDefault = settings.ai_policy_default;
  const {
    control,
    handleSubmit,
    reset,
    setValue,
    setError,
    watch,
    formState: { errors, isDirty },
  } = useForm<AgentPolicyFormValues>({
    resolver: zodResolver(AgentPolicyFormSchema),
    defaultValues: agentPolicyFormValues(settings.agent_settings),
  });
  const values = watch();

  const save = useMutation({
    mutationFn: (next: AgentPolicyFormValues) => saveSettings(agentPolicyInput(base, next, base.updated_at)),
    meta: { errorToast: false },
    onSuccess: (saved) => {
      queryClient.setQueryData(settingsQuery.queryKey, saved);
      void queryClient.invalidateQueries({ queryKey: reachabilityQuery.queryKey });
      setBase(saved);
      setConflict(false);
      reset(agentPolicyFormValues(saved.agent_settings));
      showToast(saved.effective_render_mode === 'static' ? 'Saved. The site is rebuilding with the new rules.' : 'Saved. The site cache is cleared, so the new rules apply now.');
    },
    onError: (err) => {
      if (err instanceof ApiError && err.status === 409) {
        setConflict(true);
        return;
      }
      setConflict(false);
      applyServerErrors(err, setError, []);
    },
  });

  const busy = save.isPending;
  const unsaved = isDirty || busy;
  const blocker = useBlocker({
    shouldBlockFn: ({ current, next }) => unsaved && next.pathname !== current.pathname,
    enableBeforeUnload: () => unsaved,
    withResolver: true,
  });

  async function reloadSettings() {
    setReloading(true);
    try {
      const fresh = await queryClient.query({ ...settingsQuery, staleTime: 0 });
      setBase(fresh);
      setConflict(false);
      reset(agentPolicyFormValues(fresh.agent_settings));
    } catch (err) {
      setError('root.server', { message: errorText(err) });
    } finally {
      setReloading(false);
    }
  }

  return (
    <form id={formId} className="ag-policy" aria-label="AI usage policy" noValidate onSubmit={handleSubmit((next) => save.mutate(next))}>
      <FormAlert errors={errors} />
      {conflict && (
        <div className="pg-alert" role="alert">
          <p>
            These settings changed since you opened them. Your edits are still here; reload the settings to see the latest
            values.
          </p>
          <div className="pg-row">
            <Button size="sm" disabled={reloading} onClick={() => void reloadSettings()}>
              {reloading ? 'Reloading…' : 'Reload settings'}
            </Button>
          </div>
        </div>
      )}
      <Card title="What AI may do with your content" description="Published as Content-Signal in robots.txt and on every page.">
        <div className="ag-switches">
          {policySwitches.map((sw) => {
            const stored = values[sw.key];
            const effective = effectiveSwitch(values, defaults, sw.key);
            return (
              <div key={sw.key} className="ag-switch">
                <Controller
                  control={control}
                  name={sw.key}
                  render={({ field }) => (
                    <Switch checked={effective} disabled={busy} onCheckedChange={field.onChange}>
                      {sw.label}
                    </Switch>
                  )}
                />
                <p className="pg-note">{sw.help}</p>
                <p className="ag-source">
                  {stored === null ? (
                    <>Following the server default ({onOff(defaults[sw.key])}).</>
                  ) : (
                    <>
                      Set here. Server default: {onOff(defaults[sw.key])}.{' '}
                      <button type="button" className="ag-link" disabled={busy} onClick={() => setValue(sw.key, null, { shouldDirty: true })}>
                        Use the server default<span className="visually-hidden"> for {sw.label}</span>
                      </button>
                    </>
                  )}
                </p>
              </div>
            );
          })}
        </div>
      </Card>
      <Card title="Crawler rules" description="Allow or block one crawler on its own. Allow lifts only that crawler's block in robots.txt; Block disallows it whatever the policy says.">
        <div className="pg-tbl pg-wide pg-stack ag-crawlers">
          <Table label="Crawler rules">
            <thead>
              <tr>
                <th scope="col">Crawler</th>
                <th scope="col">Purpose</th>
                <th scope="col">Rule</th>
                <th scope="col">Effect</th>
              </tr>
            </thead>
            <tbody>
              {ADMIN_CRAWLERS.map((crawler) => {
                const choice = values.crawlers[crawler.userAgent] ?? 'follow';
                const allowed = crawlerAllowed(values, defaults, crawler);
                return (
                  <tr key={crawler.userAgent}>
                    <td>
                      <span className="ag-crawler">{crawler.userAgent}</span>
                      <span className="ag-note">{crawler.note}</span>
                      <a href={crawler.source} target="_blank" rel="noreferrer">
                        Source<span className="visually-hidden"> for {crawler.userAgent}</span> <ExternalLink size={12} aria-hidden />
                      </a>
                    </td>
                    <td data-label="Purpose">{purposeLabel(crawler.purpose)}</td>
                    <td className="ag-rule-cell">
                      <Controller
                        control={control}
                        name={`crawlers.${crawler.userAgent}`}
                        render={({ field }) => (
                          <RadioGroup label={`Rule for ${crawler.userAgent}`} className="ag-rule" disabled={busy} value={field.value} onValueChange={field.onChange}>
                            <Radio value="follow">Follow policy</Radio>
                            <Radio value="allow">Allow</Radio>
                            <Radio value="block">Block</Radio>
                          </RadioGroup>
                        )}
                      />
                    </td>
                    <td data-label="Effect">
                      {allowed ? 'Allowed' : 'Blocked'}
                      {choice === 'follow' ? `, follows ${purposeLabel(crawler.purpose)}` : ' on its own'}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </Table>
        </div>
      </Card>
      <div className="pg-row ag-save">
        <Button type="submit" variant="primary" disabled={save.isPending || !isDirty}>
          <Save size={16} aria-hidden /><span>{save.isPending ? 'Saving…' : 'Save AI rules'}</span>
        </Button>
        <span aria-live="polite" className="pg-note">
          {save.isPending ? 'Saving…' : isDirty ? 'Unsaved changes.' : ''}
        </span>
      </div>
      <p className="pg-note">
        {settings.effective_render_mode === 'static'
          ? 'After you save, the site rebuilds; robots.txt changes when the build finishes.'
          : 'After you save, the site clears its cache; robots.txt changes on the next request.'}{' '}
        A custom robots.txt in Settings → SEO replaces these rules.
      </p>
      <Dialog
        open={blocker.status === 'blocked'}
        onOpenChange={(open) => !open && blocker.reset?.()}
        size="sm"
        title="Leave without saving?"
        description={save.isPending ? 'A save is still running.' : 'Your AI rule changes are not saved yet.'}
        footer={
          <>
            <Button onClick={() => blocker.proceed?.()}>Leave</Button>
            <Button variant="primary" onClick={() => blocker.reset?.()}>
              Stay
            </Button>
          </>
        }
      />
    </form>
  );
}
