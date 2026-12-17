const zoneFormats = new Map<string, Intl.DateTimeFormat>();

export function dateTimeInZone(date: Date, timeZone: string): string {
  const format = zoneFormats.get(timeZone) ?? new Intl.DateTimeFormat('en-CA', {
    timeZone, year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hourCycle: 'h23',
  });
  zoneFormats.set(timeZone, format);
  const parts = format.formatToParts(date);
  const field = (type: string) => parts.find((part) => part.type === type)?.value;
  return `${field('year')}-${field('month')}-${field('day')}T${field('hour')}:${field('minute')}`;
}

export function zonedInstant(value: string, timeZone: string): { kind: 'valid'; instant: string } | { kind: 'invalid' | 'ambiguous' } {
  if (!/^\d{4}-\d{2}-\d{2}T([01]\d|2[0-3]):[0-5]\d$/.test(value)) return { kind: 'invalid' };
  const wall = Date.parse(`${value}Z`);
  if (!Number.isFinite(wall)) return { kind: 'invalid' };
  const candidates = new Set<number>();
  for (const hours of [-36, 0, 36]) {
    const sample = wall + hours * 3_600_000;
    const offset = Date.parse(`${dateTimeInZone(new Date(sample), timeZone)}Z`) - sample;
    const candidate = wall - offset;
    if (dateTimeInZone(new Date(candidate), timeZone) === value) candidates.add(candidate);
  }
  const first = [...candidates][0];
  if (candidates.size > 1) return { kind: 'ambiguous' };
  return first === undefined ? { kind: 'invalid' } : { kind: 'valid', instant: new Date(first).toISOString() };
}

export function pickerDays(month: string): Array<string | null> {
  const first = new Date(`${month}-01T12:00:00Z`);
  const offset = (first.getUTCDay() + 6) % 7;
  const last = new Date(first);
  last.setUTCMonth(last.getUTCMonth() + 1, 0);
  const count = last.getUTCDate();
  return Array.from({ length: Math.ceil((offset + count) / 7) * 7 }, (_, index) => {
    const day = index - offset + 1;
    return day > 0 && day <= count ? `${month}-${String(day).padStart(2, '0')}` : null;
  });
}

export function stepDate(day: string, amount: number): string {
  const date = new Date(`${day}T12:00:00Z`);
  date.setUTCDate(date.getUTCDate() + amount);
  return date.toISOString().slice(0, 10);
}

export function stepMonth(day: string, amount: number): string {
  const date = new Date(`${day}T12:00:00Z`);
  const number = date.getUTCDate();
  date.setUTCDate(1);
  date.setUTCMonth(date.getUTCMonth() + amount + 1, 0);
  date.setUTCDate(Math.min(number, date.getUTCDate()));
  return date.toISOString().slice(0, 10);
}
