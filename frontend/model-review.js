import { call, errorText } from './desktop.js';
import { t, translateError } from './i18n.js';
import { el, setMessage } from './ui.js';

// Whether the agents that are signed in on this PC may work in the background.
export function createModelReview({ perform }) {
  const control = el('model-review');

  async function load() {
    try {
      const { Allowed, Fixed } = await call('ModelReview');
      control.checked = Allowed;
      control.disabled = Boolean(Fixed);
      setMessage('model-review-status', Fixed && t('modelReviewFixed'));
    } catch (error) {
      setMessage('model-review-status', translateError(errorText(error)), true);
    }
  }

  control.addEventListener('change', () => perform(control, async () => {
    try { await call('SetModelReview', control.checked); } finally { await load(); }
  }));

  return { load };
}
