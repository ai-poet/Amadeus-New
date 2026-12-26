<template><footer class="note"><slot /></footer></template>

<style scoped>
.note {
  flex: 0 0 auto;
  height: var(--h-footnote);
  display: grid;
  place-items: center;
  padding: 0 20px;
  text-align: center;
  border-top: 1px solid var(--line);
  background: var(--bg-bar);
  font-family: var(--font-mono);
  font-size: 9px;
  letter-spacing: 0.18em;
  color: var(--text-3);
}
</style>
