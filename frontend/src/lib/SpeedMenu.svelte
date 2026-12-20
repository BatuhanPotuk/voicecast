<script lang="ts">
  import Icon from "./Icon.svelte";
  import { t } from "./i18n.svelte";
  import { PLAYBACK_RATES } from "./player.svelte";

  let {
    value,
    onchange,
    rates = PLAYBACK_RATES,
  }: {
    value: number;
    onchange: (rate: number) => void;
    rates?: readonly number[];
  } = $props();

  let root: HTMLElement;
  let open = $state(false);

  const isSelected = (rate: number) => Math.abs(value - rate) < 0.001;

  function pick(rate: number) {
    onchange(rate);
    open = false;
  }
</script>

<svelte:window
  onclick={(e) => open && !root.contains(e.target as Node) && (open = false)}
  onkeydown={(e) => open && e.key === "Escape" && (open = false)}
/>

<div class="speed" bind:this={root}>
  <button
    type="button"
    class="trigger num"
    class:active={!isSelected(1)}
    onclick={() => (open = !open)}
    aria-haspopup="menu"
    aria-expanded={open}
    title={t("Playback speed", "Oynatma hızı")}
  >
    <span>{value}x</span>
    <Icon name="caret-down" size={12} />
  </button>

  {#if open}
    <div class="menu" role="menu" aria-label={t("Playback speed", "Oynatma hızı")}>
      <div class="head">{t("Playback speed", "Oynatma hızı")}</div>
      {#each rates as rate (rate)}
        {@const active = isSelected(rate)}
        <button
          type="button"
          role="menuitemradio"
          aria-checked={active}
          class="item num"
          class:active
          onclick={() => pick(rate)}
        >
          <span class="mark">
            {#if active}
              <Icon name="check" size={14} />
            {/if}
          </span>
          <span class="label">{rate === 1 ? t("Normal", "Normal") : `${rate}x`}</span>
          {#if rate === 1}
            <span class="dim hint">1x</span>
          {/if}
        </button>
      {/each}
    </div>
  {/if}
</div>

<style>
  .speed { position: relative; flex: none; }
  .trigger {
    min-width: 60px;
    padding: 0 9px;
    gap: 5px;
    font-weight: 600;
  }
  .trigger.active {
    color: var(--lamp);
    border-color: rgba(245, 185, 66, 0.5);
  }
  .menu {
    position: absolute;
    right: 0;
    bottom: calc(100% + 6px);
    z-index: 9;
    width: 156px;
    display: flex;
    flex-direction: column;
    padding: 5px;
    border: 1px solid var(--edge);
    border-radius: 10px;
    background: var(--raised);
    box-shadow: 0 10px 28px rgba(0, 0, 0, 0.42);
  }
  .head {
    padding: 5px 8px 6px;
    margin-bottom: 3px;
    border-bottom: 1px solid var(--edge);
    color: var(--dim);
    font-size: 11px;
    font-weight: 600;
  }
  .item {
    width: 100%;
    height: 29px;
    padding: 0 8px;
    border: 0;
    border-radius: 6px;
    background: transparent;
    justify-content: flex-start;
    gap: 8px;
    font-size: 13px;
  }
  .item:hover { background: var(--booth); }
  .item.active { color: var(--lamp); font-weight: 600; }
  .mark {
    width: 14px;
    height: 14px;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    flex: none;
  }
  .label { flex: 1; text-align: left; }
  .hint { font-size: 11px; font-weight: 500; }
</style>
