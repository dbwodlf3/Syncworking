export const el = (id) => document.getElementById(id);

export function bindIconAction(control, label, target, action) {
  control.title = label;
  control.setAttribute('aria-label', `${label} · ${target}`);
  control.addEventListener('click', action);
}

export function button(label, action) {
  const control = document.createElement('button');
  control.type = 'button';
  control.className = 'secondary';
  control.textContent = label;
  control.addEventListener('click', action);
  return control;
}

export function row(title, text, control, status) {
  const item = document.createElement('li');
  const description = document.createElement('div');
  const name = document.createElement('strong');
  name.textContent = title;
  description.append(name);
  if (text) {
    const detail = document.createElement('small');
    detail.textContent = text;
    description.append(detail);
  }
  if (status) {
    const badge = document.createElement('small');
    badge.className = 'record-status';
    badge.textContent = status;
    description.append(badge);
  }
  item.append(description);
  if (control) item.append(control);
  return item;
}

export function setMessage(id, message = '') {
  const node = el(id);
  node.textContent = message;
  node.hidden = !message;
}
