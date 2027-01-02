// @vitest-environment happy-dom
import { expect, it } from 'vitest';
import { mount } from '@vue/test-utils';
import StageReceiptBadge from './StageReceiptBadge.vue';

it('同类更新保留回执节点，坏图撤位，切换事件后恢复图片，结束清槽', async () => {
  const receipt = { id: 'R01' as const, text: '收到轻抚', iconPath: '/stickers/receipt/pet.webp', seq: 1 };
  const view = mount(StageReceiptBadge, { props: { receipt } });
  const first = view.get('[role="status"]').element;
  await view.get('img').trigger('error');
  expect(view.find('img').exists()).toBe(false);
  expect(view.text()).toBe('收到轻抚');
  await view.setProps({ receipt: { ...receipt, seq: 2 } });
  expect(view.get('[role="status"]').element).toBe(first);
  expect(view.find('img').exists()).toBe(false);
  await view.setProps({ receipt: { id: 'R04', text: '收到心意', iconPath: '/stickers/receipt/heart.webp' } });
  expect(view.findAll('[role="status"]')).toHaveLength(1);
  expect(view.get('img').attributes('width')).toBe('24');
  expect(view.text()).toBe('收到心意');
  await view.setProps({ receipt: null });
  expect(view.find('[role="status"]').exists()).toBe(false);
  view.unmount();
});
