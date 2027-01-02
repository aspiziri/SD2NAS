// How far a press may move and still be a tap, in pixels.
export const TAP_SLOP = 10;

// Decides what a finished pointer gesture on the preview means. dx and dy
// are the movement from press to release, x the release position and width
// the stage width. A gesture that involved more than one finger (a pinch)
// means nothing. Without tapSteps (a playing video) every tap toggles. On a
// zoomed photo every tap toggles too, and a drag only pans, also one that
// came back to where it began (moved: it was ever TAP_SLOP away).
export function classifyGesture({ dx, dy, x, width, multi, tapSteps = true, zoomed = false, moved = false }) {
  if (multi) return null;
  const ax = Math.abs(dx);
  const ay = Math.abs(dy);
  const tap = ax < TAP_SLOP && ay < TAP_SLOP;
  if (zoomed) return tap && !moved ? 'toggle' : null;
  if (ax > 50 && ax > ay) return dx < 0 ? 'next' : 'prev';
  if (dy > 80 && dy > ax) return 'close';
  if (tap) {
    if (!tapSteps) return 'toggle';
    const third = width / 3;
    if (x < third) return 'prev';
    if (x > 2 * third) return 'next';
    return 'toggle';
  }
  return null;
}
