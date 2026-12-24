// What an edit removes and adds, and two versions of which neither came first.
export const changeMarks = { original: '−', copy: '+' };
export const versionMarks = { original: '<', copy: '>' };

export function diffHunks(hunks, marks) {
  const node = (name, ...children) => {
    const part = document.createElement('div');
    part.className = name;
    part.append(...children);
    return part;
  };
  return hunks.map((lines) => node('diff-hunk', ...lines.map(({ Kind, OriginalLine, CopyLine, Text }) => {
    const line = node('diff-line', ...[OriginalLine || '', CopyLine || '', marks[Kind] ?? ' ', Text].map((value) => {
      const field = document.createElement('span');
      field.textContent = value;
      return field;
    }));
    line.dataset.kind = Kind;
    return line;
  })));
}

export function plainText(text) {
  const preview = document.createElement('pre');
  preview.textContent = text;
  return preview;
}
