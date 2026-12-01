import { createSeedDatabase, type MockDatabase } from './seed';

export type { MockDatabase };

const STORAGE_KEY = 'mk.mock.db.v3';

let memoryDb: MockDatabase | null = null;

function canUseStorage(): boolean {
  try {
    return typeof localStorage !== 'undefined' && typeof localStorage.getItem === 'function';
  } catch {
    return false;
  }
}

export function getMockDb(): MockDatabase {
  if (memoryDb) return memoryDb;
  if (canUseStorage()) {
    try {
      const raw = localStorage.getItem(STORAGE_KEY);
      if (raw) {
        memoryDb = JSON.parse(raw) as MockDatabase;
        return memoryDb;
      }
    } catch {
      // ignore corrupted storage
    }
  }
  memoryDb = createSeedDatabase();
  saveMockDb(memoryDb);
  return memoryDb;
}

export function saveMockDb(db: MockDatabase): void {
  memoryDb = db;
  if (canUseStorage()) {
    try {
      localStorage.setItem(STORAGE_KEY, JSON.stringify(db));
    } catch {
      // ignore quota error
    }
  }
}

export function resetMockDb(opts?: { keepUser?: boolean }): MockDatabase {
  const prevUserId = opts?.keepUser ? memoryDb?.currentUserId ?? null : null;
  const fresh = createSeedDatabase();
  if (opts?.keepUser) {
    fresh.currentUserId = prevUserId;
  }
  saveMockDb(fresh);
  return fresh;
}
