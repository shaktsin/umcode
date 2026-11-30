<script lang="ts">
  import { app } from '$lib/stores/app.svelte';
  import { errMsg } from '$lib/format';
  import type { Turn } from '$lib/types';
  let { turn }: { turn: Turn } = $props();
  let busy = $state(false);
  let verdict = $state('');
  let error = $state('');

  async function review() {
    busy = true;
    error = '';
    try {
      verdict = await app.call<string>('jev/review', { threadId: turn.threadId, turnId: turn.id }, 65_000);
    } catch (e) {
      error = errMsg(e);
    } finally {
      busy = false;
    }
  }
</script>

<div class="my-2 text-xs">
  <button class="btn-outline" disabled={busy} onclick={review}>{busy ? 'Reviewing…' : 'Review with Jev'}</button>
  <p class="mt-1 text-muted">Sends this turn’s request, reply, recorded diffs and verification results to TypeSafe.</p>
  <div aria-live="polite">
    {#if verdict}<p class="mt-2 font-medium">Jev review · {verdict}</p>{/if}
    {#if error}<p class="mt-1 text-red-600">{error}</p>{/if}
  </div>
</div>
