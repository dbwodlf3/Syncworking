function diffLine(line) {
  const display = document.createElement('div');
  display.className = 'conflict-diff-line';
  display.dataset.kind = line.Kind;
  const mark = line.Kind === 'original' ? '−' : line.Kind === 'copy' ? '+' : ' ';
  for (const value of [line.OriginalLine || '', line.CopyLine || '', mark, line.Text]) {
    const field = document.createElement('span');
    field.textContent = value;
    display.append(field);
  }
  return display;
}

export function diffHunk(lines) {
  const group = document.createElement('div');
  group.className = 'conflict-diff-hunk';
  group.append(...lines.map(diffLine));
  return group;
}
