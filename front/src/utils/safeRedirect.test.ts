import { describe, expect, it } from 'vitest';
import { safeRedirect } from './safeRedirect';

describe('safeRedirect', () => {
  it('allows relative internal routes and blocks external or malformed redirects', () => {
    expect(safeRedirect('/s/dev-space/kb')).toBe('/s/dev-space/kb');
    expect(safeRedirect('/s/s1/documents?q=abc#top')).toBe('/s/s1/documents?q=abc#top');
    expect(safeRedirect('https://evil.com')).toBe('/');
    expect(safeRedirect('//evil.com/phish')).toBe('/');
    expect(safeRedirect('/\\evil.com')).toBe('/');
    expect(safeRedirect('javascript:alert(1)')).toBe('/');
    expect(safeRedirect(null, '/login')).toBe('/login');
  });
});
