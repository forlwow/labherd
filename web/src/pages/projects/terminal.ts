// Keep raw bytes until rendering. A range can end in the middle of a UTF-8
// character or escape sequence. The next chunk completes it.
import { decodeBytes, type FileResult } from '../../api/results';

export interface OutputWindow {
  start: number;
  next: number;
  bytes: Uint8Array;
  cursor?: string;
  finished: boolean;
  reset?: boolean;
  eof?: boolean;
  modified?: string;
}

export const CHUNK = 64 << 10;

// A manual page starts at a byte offset. Read up to three preceding bytes
// so that a UTF-8 code point split across pages appears once, on the new page.
export function pageRange(offset: number) {
  const overlap = Math.min(3, offset);
  return { offset: offset - overlap, limit: CHUNK + overlap };
}

export function trimPage(page: OutputWindow, offset: number) {
  let skip = Math.min(Math.max(0, offset - page.start), page.bytes.length);
  while (skip > 0 && ((page.bytes[skip] ?? 0) & 0xc0) === 0x80) skip--;
  return { ...page, start: page.start + skip, bytes: page.bytes.subarray(skip) };
}

export function appendOutput(
  prev: OutputWindow | undefined,
  part: FileResult,
  finished: boolean,
): OutputWindow {
  const add = decodeBytes(part.data);
  const next = part.next_offset ?? 0;
  if (part.reset || prev?.next !== next - add.length) prev = undefined;
  const kept = prev?.bytes.slice(-(4 * CHUNK - add.length));
  const bytes = new Uint8Array((kept?.length ?? 0) + add.length);
  if (kept) bytes.set(kept);
  bytes.set(add, kept?.length ?? 0);
  return {
    bytes,
    start: next - bytes.length,
    next,
    cursor: part.cursor,
    eof: part.eof,
    reset: part.reset || prev?.reset,
    modified: part.entry?.modified,
    finished,
  };
}

const COLORS = [
  '#b8c8d7',
  '#ff9898',
  '#91e5b1',
  '#ffd586',
  '#8ac7ff',
  '#e5aeff',
  '#7dd6d5',
  '#f0f4fa',
];
const ESCAPE = String.fromCharCode(27);
const CONTROL = /[^\P{Cc}\t\n]/gu;
const ANSI = new RegExp(
  ESCAPE + '(?:\\[([0-9;]*)m|\\[[0-?]*[ -/]*[@-~]|\\][^\\x07\\x1b]*(?:\\x07|\\x1b\\\\|$)|.)',
  'g',
);

// Treat terminal data as text. Recognize only foreground colors; never execute
// OSC hyperlinks, clipboard escapes or arbitrary style strings.
export function terminalText(bytes: Uint8Array, filter: string, finished: boolean) {
  const decoded = new TextDecoder().decode(bytes, { stream: !finished });
  const lines = decoded
    .replaceAll('\r\n', '\n')
    .split('\n')
    .map((line) => {
      const value = line.replace(/\r$/, '');
      return value.slice(value.lastIndexOf('\r') + 1);
    });
  const needle = filter.toLowerCase();
  const joined = (
    needle ? lines.filter((line) => line.replace(ANSI, '').toLowerCase().includes(needle)) : lines
  ).join('\n');
  const spans: Array<{ text: string; color?: string }> = [];
  let offset = 0;
  let color: string | undefined;
  for (const match of joined.matchAll(ANSI)) {
    if (match.index > offset)
      spans.push({ text: joined.slice(offset, match.index).replace(CONTROL, ''), color });
    offset = match.index + match[0].length;
    if (match[1] != null) {
      for (const code of match[1].split(';').map(Number)) {
        if (code === 0 || code === 39) color = undefined;
        if (code >= 30 && code <= 37) color = COLORS[code - 30];
        if (code >= 90 && code <= 97) color = COLORS[code - 90];
      }
    }
    if (spans.length >= 2048) break;
  }
  spans.push({ text: joined.slice(offset).replace(ANSI, '').replace(CONTROL, ''), color });
  return spans;
}
