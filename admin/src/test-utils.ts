export function must<T>(value: T | undefined, name: string): T {
  if (value === undefined) throw new Error(`${name} is missing`);
  return value;
}

export function mustAt<T>(items: readonly T[] | undefined, index: number): T {
  return must(items?.[index], `item ${index}`);
}
