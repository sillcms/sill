declare module "bun:test" {
  type TestBody = () => void | Promise<void>;
  export function test(name: string, body: TestBody): void;
  export function expect<T>(actual: T): {
    toBe(expected: unknown): void;
    toEqual(expected: unknown): void;
    toContain(expected: string): void;
    not: {
      toBe(expected: unknown): void;
      toEqual(expected: unknown): void;
      toContain(expected: string): void;
    };
  };
}
