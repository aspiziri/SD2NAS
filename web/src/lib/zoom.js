// The full-screen viewer's zoom (MYPR-707). A view is { scale, x, y }: scale
// is relative to Fit (1), x and y how far the photo's centre is from the
// window's, in pixels. Points are measured from the window's centre too.
// box is { width, height, imgWidth, imgHeight }: the window and the photo at Fit.
export const FIT = { scale: 1, x: 0, y: 0 };
export const LEVELS = [1, 1.5, 2, 3, 4];
export const MAX_ZOOM = LEVELS[LEVELS.length - 1];
const NEARLY_FIT = 1.05; // the readout would say 1×

const clamp = (v, lo, hi) => Math.min(hi, Math.max(lo, v));

// clampPan stops the photo at its edges, and centres it along an axis that
// fits inside the window.
export function clampPan(view, box) {
  const limit = (img, win) => Math.max(0, (img * view.scale - win) / 2);
  const lx = limit(box.imgWidth, box.width);
  const ly = limit(box.imgHeight, box.height);
  // || 0: a limit of 0 would otherwise make -0
  return { scale: view.scale, x: clamp(view.x, -lx, lx) || 0, y: clamp(view.y, -ly, ly) || 0 };
}

// zoomAt sets the scale, keeping what is under point where it is.
export function zoomAt(view, scale, point, box) {
  const s = clamp(scale, 1, MAX_ZOOM);
  if (s === 1) return FIT;
  const k = s / view.scale;
  return clampPan({ scale: s, x: point.x - (point.x - view.x) * k, y: point.y - (point.y - view.y) * k }, box);
}

export function panBy(view, dx, dy, box) {
  return clampPan({ scale: view.scale, x: view.x + dx, y: view.y + dy }, box);
}

// pinch follows two fingers from where they were to where they are: they
// zoom by how far they spread, and pan by how far their midpoint moved.
export function pinch(view, [a0, b0], [a, b], box) {
  const dist = (p, q) => Math.hypot(p.x - q.x, p.y - q.y);
  const mid = (p, q) => ({ x: (p.x + q.x) / 2, y: (p.y + q.y) / 2 });
  const before = dist(a0, b0);
  const m0 = mid(a0, b0);
  const m = mid(a, b);
  const zoomed = before > 0 ? zoomAt(view, (view.scale * dist(a, b)) / before, m0, box) : view;
  return panBy(zoomed, m.x - m0.x, m.y - m0.y, box);
}

// settle makes a view that is all but Fit Fit, so that swipes step again.
export const settle = (view) => (view.scale < NEARLY_FIT ? FIT : view);

// The next level above (dir 1) or below (dir -1) a scale, which wheel and
// pinch may have left between two levels.
export function nextLevel(scale, dir) {
  if (dir > 0) return LEVELS.find((l) => l > scale) ?? MAX_ZOOM;
  return LEVELS.findLast((l) => l < scale) ?? 1;
}

// wheelFactor is what one wheel event multiplies the scale by. Browsers send
// a trackpad pinch as a wheel with Ctrl held and much smaller steps. One event
// is limited, as some mice send very large ones.
export function wheelFactor({ deltaY, deltaMode = 0, ctrlKey = false }) {
  const px = deltaY * (deltaMode === 1 ? 16 : deltaMode === 2 ? 400 : 1); // lines, pages
  return Math.exp(clamp(-px * (ctrlKey ? 0.01 : 0.002), -0.3, 0.3));
}

export function zoomLabel(scale) {
  return scale === 1 ? 'Fit' : `${Math.round(scale * 10) / 10}×`;
}
