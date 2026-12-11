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

type ReminderToasts = {
  show: (message: string, onLater: () => void, onClose: () => void) => void;
  close: (id: string) => void;
};

// Shows the reminder toast when it is due and returns a function that takes it
// away again. The shell calls that on unmount, so the toast does not outlive a
// sign-out; closing it that way does not count as choosing Later.
export function mountPasswordReminder(user: Profile, storage: ReminderStorage, toasts: ReminderToasts): () => void {
  const message = passwordReminder(user, storage);
  if (message === null) return () => {};
  let unmounting = false;
  toasts.show(
    message,
    () => toasts.close(passwordReminderId),
    () => {
      if (!unmounting) dismissPasswordReminder(user.id, storage);
    },
  );
  return () => {
    unmounting = true;
    toasts.close(passwordReminderId);
  };
}
