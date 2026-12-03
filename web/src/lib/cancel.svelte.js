// Cancelling a queued promote: its folders stay in staging and can be changed
// again. Staging (its progress panel and folders) and the Folder page's title
// row (MYPR-476) share it; cancel.job is the job being cancelled, 0 = none.
import { api } from './api.js';
import { live } from './live.svelte.js';
import { loadPromoteQueue } from './views.js';
import { describeError } from './messages.js';
import { toast } from './toast.svelte.js';

export const cancel = $state({ job: 0 });

export async function cancelPromote(job) {
  cancel.job = job.id;
  try {
    const res = await api(`/api/staging/promote/${job.id}`, { method: 'DELETE' });
    toast(`Cancelled the promote of ${res.job.folders.map((f) => `“${f.name}”`).join(', ')}.`);
    await loadPromoteQueue(live, () => api('/api/staging/promote'));
  } catch (err) {
    toast(describeError(err), 'bad');
  } finally {
    cancel.job = 0;
  }
}
