import { createFileRoute } from '@tanstack/react-router';
import { SettingsPage, settingsLoader } from './index';

export const Route = createFileRoute('/_app/settings/editorial')({
  loader: settingsLoader,
  component: () => <SettingsPage section="editorial" />,
});
