// watchApply runs an archive change's Apply and keeps track of it while
// it runs (MYPR-588): the apply request answers only when every file is
// done, which for Shift times can take a while, so the dialog polls the
// change for progress meanwhile. It settles, one way or another:
//   - the request answers: { result } (the engine's Result);
//   - the server answers with an error (4xx: refused, nothing applied; 5xx:
//     it failed part way and the engine has already settled the change):
//     it throws that error, so its message reaches the owner;
//   - there is no answer from SD2NAS (the network failed, or a proxy in
//     front of it gave up, with no SD2NAS error body): the change itself
//     says how it ended, polled until it isn't applying any more: { changeset };
//   - no file finishes for stallMs, or the polls fail (or don't answer
//     within pollTimeoutMs) failLimit times in a row: it throws a
//     WatchError saying the change may still finish.
// The dialog shows progress through onProgress({ done, total }).

export class WatchError extends Error {
  constructor(message) {
    super(message);
    this.name = 'WatchError';
  }
}

// stepsRun counts a change's steps that have run: done, skipped or undone (a step put back).
export function stepsRun(changeset) {
  const steps = changeset?.steps ?? [];
  return { done: steps.filter((s) => !['planned', 'pending'].includes(s.state)).length, total: steps.length };
}

// answered reports whether err is SD2NAS's own answer: its errors always
// carry a JSON {error} body (api.js keeps it in err.data). A status alone
// isn't enough: a proxy in front of it answers 502, 503, 504 or
// Cloudflare's 520–524 of its own, while the apply may still be running.
const answered = (err) => err?.status > 0 && typeof err.data?.error === 'string';

// stallFor is how long to wait for a file to finish before calling the
// apply stalled, for a plan whose largest file is maxBytes: 3 minutes,
// plus 0.3 s a MB. Each file is read and written about six times (two
// hashes, exiftool's copy, the copy's hash, both media hashes), and an
// Unraid array with parity writes can manage 20 MB/s: a 4 GB GoPro
// chapter gets 23 minutes.
export const stallFor = (maxBytes) => 180000 + Math.ceil((maxBytes || 0) / 1e6) * 300;

export async function watchApply({ start, poll, onProgress = () => {}, intervalMs = 1500, stallMs = 180000, failLimit = 5,
  pollTimeoutMs = 10000, sleep = (ms) => new Promise((r) => setTimeout(r, ms)), now = () => Date.now() }) {
  let answer = null; // { result } or { error }
  const req = start().then((result) => (answer = { result }), (error) => (answer = { error }));
  let lastDone = -1;
  let lastMove = now();
  let fails = 0;
  for (;;) {
    await Promise.race([req, sleep(intervalMs)]);
    if (answer?.result !== undefined) return { result: answer.result };
    if (answer?.error && answered(answer.error)) throw answer.error;
    let cs = null;
    try {
      // A poll that never answers (a server that froze) counts as a failed one.
      cs = await Promise.race([poll(), sleep(pollTimeoutMs).then(() => Promise.reject(new Error('no answer')))]);
      fails = 0;
    } catch {
      fails++;
      if (fails >= failLimit) {
        throw new WatchError("Lost contact with SD2NAS while it was applying the change. It may still finish: look at the Fixed tab and Quarantine in a moment.");
      }
      continue;
    }
    const p = stepsRun(cs);
    onProgress(p);
    if (p.done !== lastDone) {
      lastDone = p.done;
      lastMove = now();
    }
    if (answer?.error && cs?.state === 'planned') throw answer.error; // it never started
    if (answer?.error && cs && cs.state !== 'applying') return { changeset: cs };
    if (now() - lastMove > stallMs) {
      const mins = Math.round(stallMs / 60000);
      throw new WatchError(`No file has finished in ${mins} ${mins === 1 ? 'minute' : 'minutes'} (${p.done} of ${p.total} done). SD2NAS may still be working: look at the Fixed tab in a while, and at SD2NAS's log if nothing changes.`);
    }
  }
}

// resultOf words a change that ended without its request's answer as the
// engine's Result: its done steps, and the skipped ones with their reasons.
// A change that ended with nothing done and no reason was put back whole:
// SD2NAS stopped part way (a crash, a restart) and its recovery undid it.
export function resultOf(changeset) {
  const steps = changeset?.steps ?? [];
  const done = steps.filter((s) => s.state === 'done').length;
  let skipped = steps.filter((s) => s.state === 'skipped').map((s) => ({ from: s.from, to: s.to, reason: s.reason }));
  if (done === 0 && !skipped.some((s) => s.reason)) {
    skipped = [{ from: '', to: '', reason: 'SD2NAS stopped during the apply and put the files back.' }];
  }
  return { changeset, done, skipped };
}
