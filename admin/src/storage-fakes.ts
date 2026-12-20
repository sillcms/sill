// Storages that fail like a full or a blocked browser store, for tests.

abstract class BaseStorage implements Storage {
  [name: string]: unknown;
  get length(): number {
    return 0;
  }
  clear() {}
  getItem(_key: string): string | null {
    return null;
  }
  key(_index: number): string | null {
    return null;
  }
  removeItem(_key: string) {}
  setItem(_key: string, _value: string) {}
}

// Reads work, every write throws, as with a full quota.
export class FullStorage extends BaseStorage {
  override setItem(_key: string, _value: string) {
    throw new Error('quota');
  }
}

// Every access throws, as when the browser blocks storage.
export class BlockedStorage extends BaseStorage {
  override get length(): number {
    throw new Error('blocked');
  }
  override clear() {
    throw new Error('blocked');
  }
}
