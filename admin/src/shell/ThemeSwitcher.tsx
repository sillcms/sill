import { useMutation, useQueryClient, useSuspenseQuery } from '@tanstack/react-query';
import { Monitor, Moon, Sun } from 'lucide-react';
import { useEffect } from 'react';
import { sessionQuery } from '../api';
import { applyTheme, updateTheme } from '../appearance';
import { IconButton } from '../ui/Button';
import { Menu, MenuRadioGroup, MenuRadioItem } from '../ui/Menu';

export function ThemeSwitcher() {
  const { data: user } = useSuspenseQuery(sessionQuery);
  const queryClient = useQueryClient();
  const change = useMutation({
    mutationFn: updateTheme,
    onSuccess: (profile) => queryClient.setQueryData(sessionQuery.queryKey, profile),
  });

  useEffect(() => {
    applyTheme(user.theme, document.documentElement);
    return () => applyTheme('system', document.documentElement);
  }, [user.theme]);

  const Icon = user.theme === 'dark' ? Moon : user.theme === 'light' ? Sun : Monitor;
  return (
    <Menu
      label="Appearance"
      trigger={
        <IconButton label="Appearance">
          <Icon size={16} aria-hidden />
        </IconButton>
      }
    >
      <MenuRadioGroup
        label="Appearance"
        value={user.theme}
        onValueChange={(value) => {
          if (value === 'system' || value === 'light' || value === 'dark') change.mutate(value);
        }}
      >
        <MenuRadioItem value="system" disabled={change.isPending}>System</MenuRadioItem>
        <MenuRadioItem value="light" disabled={change.isPending}>Light</MenuRadioItem>
        <MenuRadioItem value="dark" disabled={change.isPending}>Dark</MenuRadioItem>
      </MenuRadioGroup>
    </Menu>
  );
}
