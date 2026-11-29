import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';

const { scripts } = JSON.parse(readFileSync(new URL('../package.json', import.meta.url), 'utf8'));

test('AC1 build, test and test:e2e are all defined as npm scripts', () => {
  for (const name of ['build', 'test', 'test:e2e']) {
    assert.equal(typeof scripts[name], 'string', `npm script ${name} is missing`);
    assert.notEqual(scripts[name].trim(), '', `npm script ${name} is empty`);
  }
});

test('AC1 test:e2e runs the same suite as e2e, so there is one definition of the browser tests and extra flags reach Playwright', () => {
  assert.equal(scripts['test:e2e'], 'npm run e2e --');
});
