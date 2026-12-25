import { noop, useQuery, useSuspenseQuery } from '@tanstack/react-query';
import { createFileRoute } from '@tanstack/react-router';
import { sessionQuery } from '../../../api';
import { can } from '../../../capabilities';
import { settingsQuery } from '../../../settings';
import { SettingsLayout } from '../../../settings-layout';
import { settingsSections } from '../../../settings-sections';
import { ThemeForm } from '../../../theme-form';
import { themesQuery } from '../../../themes';
import { LoadError, Page, PageHeader } from '../../../ui/Page';

export const Route = createFileRoute('/_app/settings/theme')({
  loader: ({ context }) => {
    const me = context.queryClient.getQueryData(sessionQuery.queryKey);
    if (me && can(me, 'settings:manage')) {
      void context.queryClient.query(settingsQuery).catch(noop);
      void context.queryClient.query(themesQuery).catch(noop);
    }
  },
  component: ThemePage,
});

function ThemePage() {
  const { data: me } = useSuspenseQuery(sessionQuery);
  const allowed = can(me, 'settings:manage');
  const settings = useQuery({ ...settingsQuery, enabled: allowed });
  const themes = useQuery({ ...themesQuery, enabled: allowed });
  if (!allowed) {
    return (
      <Page>
        <PageHeader title="Theme" />
        <p className="pg-alert" role="alert">
          Only administrators can manage settings.
        </p>
      </Page>
    );
  }
  const retry = () => {
    void settings.refetch();
    void themes.refetch();
  };
  return (
    <SettingsLayout active="theme">
      <Page>
        <PageHeader title="Theme" sub={settingsSections.find((section) => section.id === 'theme')?.description} />
        {settings.data && themes.data ? (
          <ThemeForm settings={settings.data} themes={themes.data} />
        ) : settings.isError || themes.isError ? (
          <LoadError what="the themes" onRetry={retry} />
        ) : (
          <p className="pg-note">Loading the themes…</p>
        )}
      </Page>
    </SettingsLayout>
  );
}
