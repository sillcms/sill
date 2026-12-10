import type { Profile } from './api';

export const passwordReminderId = 'password-reminder';

type ReminderStorage = Pick<Storage, 'getItem' | 'setItem'>;

function dismissedKey(userId: string): string {
  return `${passwordReminderId}:${userId}`;
}

// The notice text when the policy says the password is due for a change and
// the user has not chosen Later in this browser session; null otherwise.
export function passwordReminder(user: Profile, storage: ReminderStorage): string | null {
  if (!user.password_change_due || user.password_age_days == null) return null;
  if (storage.getItem(dismissedKey(user.id)) !== null) return null;
  const days = user.password_age_days === 1 ? '1 day' : `${user.password_age_days} days`;
  return `Your password is ${days} old. Change it?`;
}

export function dismissPasswordReminder(userId: string, storage: ReminderStorage): void {
  storage.setItem(dismissedKey(userId), '1');
}
