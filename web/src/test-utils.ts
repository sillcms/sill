export function mustAt<T>(items: readonly T[] | undefined, index: number): T {
  const value = items?.[index];
  if (value === undefined) throw new Error(`test array has no item ${index}`);
  return value;
}
