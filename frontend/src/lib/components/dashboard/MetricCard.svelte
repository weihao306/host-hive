<script lang="ts">
  let {
    icon,
    iconClass,
    title,
    stateText,
    stateOk = false,
    value,
    unit,
    caption,
    meterPercent = 0,
    meterClass,
    foot,
  }: {
    icon: string;
    iconClass: string;
    title: string;
    stateText: string;
    stateOk?: boolean;
    value: string;
    unit: string;
    caption: string;
    meterPercent?: number;
    meterClass: string;
    foot: string;
  } = $props();
</script>

<article class="metric card">
  <div class="metric-heading">
    <span class="metric-icon {iconClass}">{icon}</span>
    <h3>{title}</h3>
    <span class="metric-state" class:ok={stateOk}>{stateText}</span>
  </div>
  <div class="metric-value">{value}<small>{unit}</small></div>
  <p class="metric-caption">{caption}</p>
  <div class="meter">
    <i class={meterClass} style:width="{meterPercent}%"></i>
  </div>
  <p class="metric-foot">{foot}</p>
</article>

<style>
  .metric {
    padding: 19px 20px 16px;
    min-height: 183px;
  }

  .metric-heading {
    display: flex;
    align-items: center;
    gap: 9px;
  }

  .metric-icon {
    width: 31px;
    height: 31px;
    border-radius: 9px;
    display: grid;
    place-items: center;
    font-size: 17px;
  }

  .metric-icon.cpu-icon {
    background: #e7f8f2;
    color: #22a883;
  }

  .metric-icon.memory-icon {
    background: #eef0ff;
    color: #6975d8;
  }

  .metric-icon.disk-icon {
    background: #fff4e8;
    color: #de984d;
  }

  .metric-heading h3 {
    font-size: 12px;
    margin: 0;
    font-weight: 600;
  }

  .metric-state {
    margin-left: auto;
    font-size: 9px;
    color: #a17b48;
  }

  .metric-state.ok {
    color: #20a882;
  }

  .metric-value {
    font:
      700 32px Manrope,
      sans-serif;
    letter-spacing: -1px;
    margin-top: 17px;
    line-height: 1;
  }

  .metric-value small {
    font:
      500 14px "DM Sans",
      sans-serif;
    color: #7e8f8b;
    letter-spacing: 0;
    margin-left: 4px;
  }

  .metric-caption {
    font-size: 10px;
    color: #758681;
    margin: 8px 0 12px;
  }

  .meter {
    height: 4px;
    border-radius: 4px;
    background: #edf2f0;
    overflow: hidden;
  }

  .meter i {
    display: block;
    height: 100%;
    width: 0;
    border-radius: 4px;
    transition: width 0.35s;
  }

  .meter i.cpu-meter {
    background: #45c89e;
  }

  .meter i.memory-meter {
    background: #777ce3;
  }

  .meter i.disk-meter {
    background: #e7a34c;
  }

  .metric-foot {
    font-size: 9px;
    color: #9aa8a4;
    margin: 8px 0 0;
  }

  :global(html[data-theme="dark"]) .metric-caption,
  :global(html[data-theme="dark"]) .metric-value small {
    color: #9aaba5;
  }

  :global(html[data-theme="dark"]) .meter {
    background: #2c3a36;
  }

  @media (min-width: 1500px) {
    .metric {
      min-height: 195px;
    }
  }

  @media (max-width: 1050px) {
    .metric {
      padding: 16px;
    }
  }

  @media (max-width: 740px) {
    .metric {
      min-height: 170px;
    }

    .metric-value {
      margin-top: 14px;
    }
  }
</style>
