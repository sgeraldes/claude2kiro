// Reads Claude Desktop's feature-flag disk cache (userData/fcache) and prints
// the state of the given flag ids. Read-only.
// Usage: node fcache-flags.cjs <path-to-fcache> <id> [id...]
const fs = require('fs');
const zlib = require('zlib');

const [file, ...ids] = process.argv.slice(2);
const raw = fs.readFileSync(file);
const cache = JSON.parse(zlib.gunzipSync(raw.subarray(8)).toString('utf8'));
console.log('timestamp', new Date(cache.timestamp).toISOString(), 'mode', cache.mode, 'origin', cache.origin);
console.log('features', Object.keys(cache.features || {}).length);
for (const id of ids) {
  const f = (cache.features || {})[id];
  console.log(id, f === undefined ? 'absent' : JSON.stringify(f).slice(0, 300));
}
