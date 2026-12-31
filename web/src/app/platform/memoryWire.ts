// JSON.parse 会抹掉同名键。仅对已通过语法解析的记忆帧/导入清单再走一遍键名，
// 识别转义后的重名，并按原始 UTF-8（含空白）计算 arguments 容量。
export function inspectMemoryJSON(raw: string, wire = false): 'INVALID_ARGUMENT' | 'TOO_LARGE' | undefined {
  const stack: { keys: Set<string>; start: number; arguments: boolean }[] = [];
  let key = '';
  for (let i = 0; i < raw.length; i++) {
    const c = raw[i];
    if (c === '"') {
      const start = i;
      while (++i < raw.length && raw[i] !== '"') if (raw[i] === '\\') i++;
      const end = i + 1;
      while (/\s/.test(raw[i + 1])) i++;
      if (raw[i + 1] === ':') {
        key = JSON.parse(raw.slice(start, end));
        const current = stack[stack.length - 1];
        if (current.keys.has(key)) return 'INVALID_ARGUMENT';
        current.keys.add(key);
      }
    } else if (c === '{' || c === '[') {
      stack.push({ keys: new Set(), start: i, arguments: wire && key === 'arguments' });
      if (stack.length > 12) return 'INVALID_ARGUMENT';
      key = '';
    } else if (c === '}' || c === ']') {
      const frame = stack.pop()!;
      if (frame.arguments && new TextEncoder().encode(raw.slice(frame.start, i + 1)).length > 512 * 1024) {
        return 'TOO_LARGE';
      }
    }
  }
}
