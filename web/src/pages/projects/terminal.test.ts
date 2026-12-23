import { expect, it } from 'vitest';
import { appendOutput, CHUNK, pageRange, terminalText, trimPage } from './terminal';

function encode(text: string) {
  return new TextEncoder().encode(text);
}
function shown(bytes: Uint8Array, filter = '', finished = false) {
  return terminalText(bytes, filter, finished)
    .map((s) => s.text)
    .join('');
}

it('reads split UTF-8 characters exactly once across manual pages', () => {
  for (const value of ['梯度', '🏁', 'A']) {
    const original = 'a'.repeat(CHUNK - 1) + value + ' end';
    const bytes = encode(original);
    const first = shown(bytes.subarray(0, CHUNK));
    const range = pageRange(CHUNK);
    const add = bytes.subarray(range.offset, range.offset + range.limit);
    const second = appendOutput(
      undefined,
      { data: btoa(String.fromCharCode(...add)), next_offset: bytes.length, eof: true },
      true,
    );
    expect(first + shown(trimPage(second, CHUNK).bytes)).toBe(original);
  }
});

it('renders progress returns, split UTF-8 and bounded foreground colors without executing controls', () => {
  const sample = encode('20%\r40%\r60%\r\n\x1b[31m错误\x1b[0m\x1b[2K\x1b]52;c;BASE64\x07\n梯度');
  const spans = terminalText(sample, '', false);
  expect(spans.map((s) => s.text).join('')).toBe('60%\n错误\n梯度');
  expect(spans.find((s) => s.text === '错误')?.color).toBeTruthy();
  expect(shown(sample, '梯')).toBe('梯度');
  expect(shown(sample.slice(0, -1))).toBe('60%\n错误\n梯');
});

it('retains an incomplete character until the next chunk, resets on rotation and caps retained bytes', () => {
  const first = appendOutput(undefined, { data: btoa('\xe6\xa2'), next_offset: 2 }, false);
  const next = appendOutput(first, { data: btoa('\xaf'), next_offset: 3 }, false);
  expect(shown(next.bytes)).toBe('梯');
  const rotated = appendOutput(next, { reset: true, data: btoa('new'), next_offset: 6 }, false);
  expect(shown(rotated.bytes)).toBe('new');
  let buf = first;
  for (let i = 0; i < 6; i++)
    buf = appendOutput(
      buf,
      { data: btoa('a'.repeat(CHUNK)), next_offset: buf.next + CHUNK },
      false,
    );
  expect(buf.bytes.length).toBe(CHUNK * 4);
  expect(buf.start).toBe(2 + CHUNK * 2);
});
