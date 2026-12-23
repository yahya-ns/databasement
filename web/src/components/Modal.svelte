<script lang="ts">
  import type { Snippet } from 'svelte';
  import { X } from '@lucide/svelte';

  interface Props {
    open: boolean;
    title: string;
    size?: 'sm' | 'md' | 'lg' | 'xl';
    onclose: () => void;
    children: Snippet;
    footer?: Snippet;
  }

  let { open, title, size = 'md', onclose, children, footer }: Props = $props();

  const sizeClass = $derived(
    size === 'sm' ? 'max-w-sm' : size === 'lg' ? 'max-w-2xl' : size === 'xl' ? 'max-w-4xl' : 'max-w-lg'
  );

  function handleKeydown(event: KeyboardEvent) {
    if (open && event.key === 'Escape') {
      event.preventDefault();
      onclose();
    }
  }
</script>

<svelte:window onkeydown={handleKeydown} />

{#if open}
  <div class="modal modal-open z-[100]" role="dialog" aria-modal="true" aria-label={title}>
    <div class="modal-box {sizeClass} max-h-[90vh] overflow-y-auto">
      <div class="mb-4 flex items-start justify-between gap-4">
        <h3 class="text-lg font-bold">{title}</h3>
        <button type="button" class="btn btn-circle btn-ghost btn-sm" onclick={onclose} aria-label="Close">
          <X size={18} />
        </button>
      </div>
      {@render children()}
      {#if footer}
        <div class="modal-action">{@render footer()}</div>
      {/if}
    </div>
    <button type="button" class="modal-backdrop" aria-label="Close" onclick={onclose}></button>
  </div>
{/if}
