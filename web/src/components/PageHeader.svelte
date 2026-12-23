<script lang="ts">
  import type { Snippet } from 'svelte';

  interface Props {
    title: string;
    description?: string;
    children?: Snippet;
  }

  let { title, description, children }: Props = $props();
</script>

<header class="flex flex-wrap items-end justify-between gap-x-4 gap-y-3">
  <div class="min-w-0">
    <h1 class="page-title">{title}</h1>
    {#if description}
      <p class="page-description">{description}</p>
    {/if}
  </div>
  {#if children}
    <div class="flex flex-wrap items-center gap-2">
      {@render children()}
    </div>
  {/if}
</header>
