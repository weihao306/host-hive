<script lang="ts">
  let {
    id,
    phrase,
    value = $bindable(""),
    label,
    hint,
    disabled = false,
    inputClass = "",
    labelClass = "",
    bindInput = $bindable<HTMLInputElement | null>(null),
    oninput,
  }: {
    id: string;
    phrase: string;
    value?: string;
    label: string;
    hint?: string;
    disabled?: boolean;
    inputClass?: string;
    labelClass?: string;
    bindInput?: HTMLInputElement | null;
    oninput?: (element: HTMLInputElement) => void;
  } = $props();
</script>

<label class={labelClass} for={id}>{label}</label>
<input
  {id}
  class={inputClass}
  bind:value
  bind:this={bindInput}
  {disabled}
  autocomplete="off"
  autocapitalize="characters"
  spellcheck="false"
  placeholder={phrase}
  oninput={(event) => oninput?.(event.currentTarget)}
/>
{#if hint}<small>{hint}</small>{/if}
