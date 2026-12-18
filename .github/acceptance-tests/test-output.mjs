import { once } from 'node:events';
import { createInterface } from 'node:readline';

const lines = createInterface({ input: process.stdin, crlfDelay: Infinity });
for await (const line of lines) {
  let event;
  try {
    event = JSON.parse(line);
  } catch {
    event = null;
  }
  if (event === null || typeof event !== 'object' || Array.isArray(event)) {
    process.exitCode = 1;
    if (!process.stderr.write(line + '\n')) await once(process.stderr, 'drain');
    continue;
  }
  if (typeof event.Output === 'string' && !process.stdout.write(event.Output)) {
    await once(process.stdout, 'drain');
  }
}
