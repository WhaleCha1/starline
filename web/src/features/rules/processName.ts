// Never extract the basename from a path. Matching only by name would silently
// broaden the requested scope to programs in unrelated directories.
export function processName(input: string): string {
  if (input.length > 255 || /[<>:"/\\|?*,\p{Cc}\p{Cf}\u2028\u2029]/u.test(input)) return '';
  const name = input.trim().toLowerCase();
  if (/^(?:con|prn|aux|nul|conin\$|conout\$|(?:com|lpt)[1-9¹²³]) *\./.test(name)) return '';
  return name.endsWith('.exe') && /[^ .]/.test(name.slice(0, -4)) ? name : '';
}
