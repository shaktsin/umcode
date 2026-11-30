<script lang="ts">
  import { app } from '$lib/stores/app.svelte';
  import { errMsg } from '$lib/format';

  let key = $state('');
  let { configured = $bindable<boolean | undefined>(), oncancel }: { configured?: boolean; oncancel: () => void } = $props();
  let busy = $state(false);

  async function update(remove = false) {
    busy = true;
    try {
      if (remove) await app.call('jev/removeKey', {});
      else await app.call('jev/setKey', { key: key.trim() });
      configured = !remove;
      key = '';
      app.toast('info', remove ? 'TypeSafe API key removed.' : 'TypeSafe API key saved.');
    } catch (error) {
      app.toast('error', errMsg(error));
    } finally {
      busy = false;
    }
  }
</script>

<form class="card p-4 mb-4 space-y-3" onsubmit={(e) => { e.preventDefault(); if (!busy && key.trim()) void update(); }}>
  <label class="form-field">
    <span>TypeSafe API key for Jev reviews</span>
    <input id="jev-provider-key" class="input max-w-md" type="password" autocomplete="off" bind:value={key} placeholder={configured ? 'Key saved · Enter a replacement' : 'Enter your TypeSafe API key'} />
  </label>
  <div class="flex justify-end gap-2">
    <button type="button" class="btn-ghost btn-sm" onclick={oncancel}>Cancel</button>
    <button type="submit" class="btn-primary" disabled={busy || !key.trim()}>Save key</button>
    {#if configured}<button type="button" class="btn-outline" disabled={busy} onclick={() => update(true)}>Remove key</button>{/if}
  </div>
</form>
