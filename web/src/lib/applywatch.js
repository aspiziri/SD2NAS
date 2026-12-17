// watchApply runs an archive change's Apply and keeps track of it while
// it runs (MYPR-588): the apply request answers only when every file is
// done, which for Shift times can take a while, so the dialog polls the
// change for progress meanwhile. It settles, one way or another:
//   - the request answers: { result } (the engine's Result);
//   - the request is refused (an answer 4xx: nothing was applied): it throws that error;
//   - the request fails some other way (the network, a proxy's timeout):
//     the change itself says how it ended, polled until it isn't applying
//     any more: { changeset };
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

const refused = (err) => err?.status >= 400 && err?.status < 500;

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
    if (answer?.error && refused(answer.error)) throw answer.error;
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
export function resultOf(changeset) {
  const steps = changeset?.steps ?? [];
  return {
    changeset,
    done: steps.filter((s) => s.state === 'done').length,
    skipped: steps.filter((s) => s.state === 'skipped').map((s) => ({ from: s.from, to: s.to, reason: s.reason })),
  };
}
