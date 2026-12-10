const { createHash } = require('node:crypto');
const { readFileSync } = require('node:fs');
const { join } = require('node:path');

const hash = createHash('sha256');
for (const name of ['package.json', 'package-lock.json']) {
  hash.update(readFileSync(join(__dirname, '..', 'web', name)));
  hash.update('\0');
}
process.stdout.write(hash.digest('hex'));
