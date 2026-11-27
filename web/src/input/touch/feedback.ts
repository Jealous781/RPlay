/** A short buzz for a virtual-pad press. iOS Safari exposes no vibrate API. */
export function tapFeedback(): void {
  if (typeof navigator !== 'undefined' && typeof navigator.vibrate === 'function') {
    navigator.vibrate(8);
  }
}
