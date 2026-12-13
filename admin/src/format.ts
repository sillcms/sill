// The admin's date and time formats in the editor's locale, built once:
// constructing an Intl.DateTimeFormat costs far more than formatting with one.
const dateTimeFormat = new Intl.DateTimeFormat(undefined, {
  year: 'numeric',
  month: 'numeric',
  day: 'numeric',
  hour: 'numeric',
  minute: 'numeric',
  second: 'numeric',
});
const dateFormat = new Intl.DateTimeFormat(undefined, { year: 'numeric', month: 'numeric', day: 'numeric' });
const shortDateFormat = new Intl.DateTimeFormat(undefined, { day: 'numeric', month: 'short', year: 'numeric' });
const timeFormat = new Intl.DateTimeFormat(undefined, { hour: 'numeric', minute: 'numeric', second: 'numeric' });
const monthDay = new Intl.DateTimeFormat('en-US', { month: 'short', day: 'numeric' });
const monthDayYear = new Intl.DateTimeFormat('en-US', { month: 'short', day: 'numeric', year: 'numeric' });

export const formatDateTime = (value: string | Date) => dateTimeFormat.format(new Date(value));
export const formatDate = (value: string | Date) => dateFormat.format(new Date(value));
// "5 Dec 2026", in the editor's order.
export const formatShortDate = (value: string | Date) => shortDateFormat.format(new Date(value));
export const formatTime = (value: string | Date) => timeFormat.format(new Date(value));
// "Dec 5", or "Dec 5, 2025" with the year.
export const formatMonthDay = (value: Date, withYear: boolean) => (withYear ? monthDayYear : monthDay).format(value);
