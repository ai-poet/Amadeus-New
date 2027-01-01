// S10 supplies the authenticated cross-device identity and a stop receipt.
// Never serialize a store, preference bag, provider or native status object.
import { profilePort } from '@/app/platform/profile';
import { getEasterEggGalleryStore, SG_EASTER_EGGS } from '@/app/services/easterEgg';
import { getUserPersona, hydrateUserPersona, personaReady } from '@/app/services/userPersona';
import { archiveState } from './localMemory';
import { exportTransfer, type TransferData, type Scope } from './transfer';

export async function exportLocalTransfer(
  selection: Scope[],
  key: Uint8Array,
  source: Parameters<typeof exportTransfer>[3] & { settings: () => TransferData['settings'] },
) {
  const client = profilePort.value;
  const subject = source.subject();
  if (!source.confirmed || !subject || !client) throw Error('FORBIDDEN');
  const values: Partial<TransferData> = {};
  const selected = [...selection];
  if (selected.includes('progress')) {
    const result = await client<{ progress: TransferData['progress'] }>('progress');
    const { checkpoint, focusSeconds, musicSeconds, completed } = result.progress;
    values.progress = { checkpoint, focusSeconds, musicSeconds, completed };
  }
  if (selected.includes('notes')) {
    if (archiveState.value !== 'primary') throw Error('LOCKED');
    const result = await client<{ content: string }>('read', {
      tool: 'memory_read',
      input: { path: 'memories/notes.md' },
    });
    values.notes = result.content;
  }
  if (selected.includes('persona')) {
    await hydrateUserPersona();
    if (!personaReady()) throw Error('LOCKED');
    values.persona = getUserPersona();
  }
  if (selected.includes('gallery')) {
    const gallery = getEasterEggGalleryStore();
    values.gallery = {};
    for (const { id } of SG_EASTER_EGGS) {
      const item = gallery[id];
      if (item) values.gallery[id] = item.count;
    }
  }
  if (selected.includes('settings')) {
    const { xRatio, yRatio, dock, skin } = source.settings();
    values.settings = { xRatio, yRatio, dock, skin };
  }
  const validSubject = () => (client === profilePort.value && source.subject() === subject ? subject : '');
  return exportTransfer(values, selected, key, {
    subject: validSubject,
    confirmed: source.confirmed,
    stopDelivery: () => source.stopDelivery(),
  });
}
