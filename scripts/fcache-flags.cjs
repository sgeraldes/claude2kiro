'use strict';
// Reads Claude Desktop's feature-flag disk cache (userData/fcache) and prints
// the state of the given flag ids. Read-only.
// Usage: node fcache-flags.cjs <path-to-fcache> <id> [id...]
const fs = require('fs');
const zlib = require('zlib');

const HEADER_BYTES = 8;

function main() {
  const [file, ...ids] = process.argv.slice(2);
  if (!file || ids.length === 0) {
    throw new Error('usage: node fcache-flags.cjs <path-to-fcache> <id> [id...]');
  }
  const raw = fs.readFileSync(file);
  if (raw.length <= HEADER_BYTES) {
    throw new Error(`${file} has ${raw.length} bytes; a flag cache has an ${HEADER_BYTES}-byte header and a gzip body`);
  }
  let cache;
  try {
    cache = JSON.parse(zlib.gunzipSync(raw.subarray(HEADER_BYTES)).toString('utf8'));
  } catch (err) {
    throw new Error(`${file} is not a Claude Desktop flag cache: ${err.message}`);
  }
  const features = cache.features || {};
  const written = Number.isFinite(cache.timestamp) ? new Date(cache.timestamp).toISOString() : 'unknown';
  console.log('written', written, 'mode', cache.mode, 'origin', cache.origin);
  console.log('features', Object.keys(features).length);
  for (const id of ids) {
    const flag = features[id];
    console.log(id, flag === undefined ? 'absent' : JSON.stringify(flag).slice(0, 300));
  }
}

try {
  main();
} catch (err) {
  console.error(err.message);
  process.exitCode = 1;
}
