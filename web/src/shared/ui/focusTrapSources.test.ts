import { existsSync, readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { describe, expect, it } from 'vitest';

const root = resolve(__dirname, '../..');
const read = (path: string) => readFileSync(resolve(root, path), 'utf8');

describe('one focus trap', () => {
  it('keeps the Escape and Tab handling only in useFocusTrap.ts', () => {
    const callers = [
      'features/keys/AddKeyModal.tsx',
      'features/photo-viewer/PhotoViewer.tsx',
      'pages/profile/ProfilePage.tsx',
      'pages/keys/AddKeyDialog.tsx',
      'pages/keys/RemoveKeyDialog.tsx',
      'app/shells/useOverlay.ts',
    ];
    for (const path of callers) {
      const source = read(path);
      expect(source.includes("'Escape'") && source.includes("'Tab'"), path).toBe(false);
    }
    const hook = read('shared/ui/useFocusTrap.ts');
    expect(hook).toContain("'Escape'");
    expect(hook).toContain("'Tab'");
  });

  it('has no private useDialog any more', () => {
    expect(existsSync(resolve(root, 'pages/keys/useDialog.ts'))).toBe(false);
  });
});
