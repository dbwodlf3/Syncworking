import { Call, Clipboard, System } from '/wails/runtime.js';

export const call = (method, ...args) => Call.ByName('main.Desktop.' + method, ...args);
export const copyText = (text) => Clipboard.SetText(text);
export const onWindows = System.Environment().then(({ OS }) => OS === 'windows');

export function errorText(error) {
  return error?.message || String(error);
}
